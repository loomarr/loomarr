package research

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

type Candidate struct {
	ClipHash      string
	Path          string
	Name          string
	SourceID      string
	InputRevision int64
	KnownEra      int
	KnownCountry  string
}

type Repository interface {
	ListCandidates(ctx context.Context, producer, producerVersion, adapter, adapterVersion string, limit int) ([]Candidate, error)
	SaveReport(ctx context.Context, report Report) error
	PromoteStoredCountries(ctx context.Context, limit int) (int, error)
}

type SignalLoader func(context.Context, Candidate) (Input, error)

type RunResult struct {
	Considered int
	Updated    int
	Failed     int
}

// A clip whose research produced no report waits before it is looked up again: firstRetry after the
// first miss, twice as long after each further one, at most lastRetry. The sources are free public
// services, the runner is asked every few minutes, and a clip nobody has written about misses every
// time.
//
// A failed model call stops the run and pauses the next ones the same way, up to modelRetry: every
// clip would fail alike, after spending its lookups and its one paid web search.
const (
	firstRetry = 15 * time.Minute
	lastRetry  = 24 * time.Hour
	modelRetry = time.Hour
)

// errModel marks a failed call to the model, as opposed to an answer that can't be used.
var errModel = errors.New("the model did not answer")

// attempt names one lookup. A changed clip, model or set of sources is a different lookup, so it
// doesn't wait for the old one's misses.
type attempt struct {
	clipHash        string
	inputRevision   int64
	producerVersion string
	adapterVersion  string
}

type miss struct {
	wait  time.Duration
	until time.Time
}

func (m miss) again(now time.Time, longest time.Duration) miss {
	wait := min(max(m.wait*2, firstRetry), longest)
	return miss{wait: wait, until: now.Add(wait)}
}

type Runner struct {
	repository Repository
	researcher *Researcher
	load       SignalLoader
	limit      func() int

	mu     sync.Mutex
	misses map[attempt]miss // in memory: a restart costs each waiting clip one early lookup
	model  miss             // set while the model doesn't answer
}

func NewRunner(repository Repository, researcher *Researcher, load SignalLoader, limit func() int) *Runner {
	if limit == nil {
		limit = func() int { return 3 }
	}
	return &Runner{repository: repository, researcher: researcher, load: load, limit: limit,
		misses: map[attempt]miss{}}
}

// missCount is how many lookups have missed. A miss is kept until its clip gets a report: a clip whose
// miss is forgotten counts as untried and goes ahead of the ones that are.
func (r *Runner) missCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.misses)
}

// due picks up to limit candidates: the ones that have never missed, then the ones whose wait is
// over, longest due first. Every clip gets its turn, even when each run ends at its first one.
func (r *Runner) due(candidates []Candidate, key func(Candidate) attempt, now time.Time, limit int) []Candidate {
	r.mu.Lock()
	defer r.mu.Unlock()
	var untried, retries []Candidate
	for _, candidate := range candidates {
		if m, seen := r.misses[key(candidate)]; !seen {
			untried = append(untried, candidate)
		} else if !now.Before(m.until) {
			retries = append(retries, candidate)
		}
	}
	slices.SortStableFunc(retries, func(a, b Candidate) int {
		return r.misses[key(a)].until.Compare(r.misses[key(b)].until)
	})
	picked := append(untried, retries...)
	return picked[:min(limit, len(picked))]
}

func (r *Runner) missed(key attempt, now time.Time, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.misses[key] = r.misses[key].again(now, lastRetry)
	if errors.Is(err, errModel) {
		r.model = r.model.again(now, modelRetry)
	}
}

func (r *Runner) settled(key attempt) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.misses, key)
	r.model = miss{}
}

func (r *Runner) modelPaused(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return now.Before(r.model.until)
}

func (r *Runner) Run(ctx context.Context) (RunResult, error) {
	var result RunResult
	if r == nil || r.repository == nil || r.researcher == nil || r.load == nil || r.limit() <= 0 {
		return result, nil
	}
	limit := r.limit()
	promoted, err := r.repository.PromoteStoredCountries(ctx, limit)
	if err != nil {
		return result, fmt.Errorf("promote stored filler context countries: %w", err)
	}
	result.Updated += promoted
	limit -= promoted
	now := r.researcher.now()
	if limit <= 0 || r.modelPaused(now) {
		return result, nil
	}
	adapter, adapterVersion := r.researcher.Identity()
	keyOf := func(candidate Candidate) attempt {
		return attempt{clipHash: candidate.ClipHash, inputRevision: candidate.InputRevision,
			producerVersion: r.researcher.version, adapterVersion: adapterVersion}
	}
	// The list is oldest first and still holds every clip that has missed, so it is asked for that
	// many more: they never hide a clip that has not been tried.
	candidates, err := r.repository.ListCandidates(ctx, r.researcher.producer, r.researcher.version,
		adapter, adapterVersion, limit+r.missCount())
	if err != nil {
		return result, fmt.Errorf("list filler context candidates: %w", err)
	}
	var failures []error
	for _, candidate := range r.due(candidates, keyOf, now, limit) {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		key := keyOf(candidate)
		result.Considered++
		input, err := r.load(ctx, candidate)
		if err != nil {
			return result, fmt.Errorf("load filler context signals for %s: %w", candidate.ClipHash, err)
		}
		input.ClipHash = candidate.ClipHash
		input.InputRevision = candidate.InputRevision
		input.SourceID = candidate.SourceID
		input.KnownEra = candidate.KnownEra
		input.KnownCountry = candidate.KnownCountry
		if input.Title == "" {
			input.Title = candidate.Name
		}
		if input.SourceKind == "" {
			input.SourceKind, _, _ = strings.Cut(candidate.SourceID, ":")
		}
		report, err := r.researcher.Research(ctx, input)
		if err != nil {
			if ctx.Err() == nil { // a run cut short says nothing about the clip
				r.missed(key, r.researcher.now(), err)
			}
			result.Failed++
			failures = append(failures, fmt.Errorf("research filler context for %s: %w", candidate.ClipHash, err))
			if errors.Is(err, errModel) {
				break
			}
			continue
		}
		if err := r.repository.SaveReport(ctx, report); err != nil {
			if ctx.Err() == nil {
				r.missed(key, r.researcher.now(), err)
			}
			result.Failed++
			failures = append(failures, fmt.Errorf("save filler context for %s: %w", candidate.ClipHash, err))
			continue
		}
		r.settled(key)
		result.Updated++
	}
	return result, errors.Join(failures...)
}
