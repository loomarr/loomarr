package research

import (
	"context"
	"errors"
	"fmt"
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
const (
	firstRetry = 15 * time.Minute
	lastRetry  = 24 * time.Hour
)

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

type Runner struct {
	repository Repository
	researcher *Researcher
	load       SignalLoader
	limit      func() int

	mu     sync.Mutex
	misses map[attempt]miss // in memory: a restart costs each waiting clip one early lookup
}

func NewRunner(repository Repository, researcher *Researcher, load SignalLoader, limit func() int) *Runner {
	if limit == nil {
		limit = func() int { return 3 }
	}
	return &Runner{repository: repository, researcher: researcher, load: load, limit: limit,
		misses: map[attempt]miss{}}
}

// waiting counts the lookups that must not run yet, and forgets those whose clip has not come back
// for a day after it could have.
func (r *Runner) waiting(now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for key, m := range r.misses {
		switch {
		case now.Before(m.until):
			n++
		case now.Sub(m.until) > lastRetry:
			delete(r.misses, key)
		}
	}
	return n
}

func (r *Runner) mustWait(key attempt, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return now.Before(r.misses[key].until)
}

func (r *Runner) missed(key attempt, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	wait := min(max(r.misses[key].wait*2, firstRetry), lastRetry)
	r.misses[key] = miss{wait: wait, until: now.Add(wait)}
}

func (r *Runner) settled(key attempt) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.misses, key)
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
	if limit <= 0 {
		return result, nil
	}
	adapter, adapterVersion := r.researcher.Identity()
	// The list still holds the waiting clips, oldest first, so it is asked for that many more: clips
	// that keep missing never take the place of one that has not been tried.
	candidates, err := r.repository.ListCandidates(ctx, r.researcher.producer, r.researcher.version,
		adapter, adapterVersion, limit+r.waiting(r.researcher.now()))
	if err != nil {
		return result, fmt.Errorf("list filler context candidates: %w", err)
	}
	var failures []error
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if result.Considered == limit {
			break
		}
		key := attempt{clipHash: candidate.ClipHash, inputRevision: candidate.InputRevision,
			producerVersion: r.researcher.version, adapterVersion: adapterVersion}
		if r.mustWait(key, r.researcher.now()) {
			continue
		}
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
				r.missed(key, r.researcher.now())
			}
			result.Failed++
			failures = append(failures, fmt.Errorf("research filler context for %s: %w", candidate.ClipHash, err))
			continue
		}
		if err := r.repository.SaveReport(ctx, report); err != nil {
			result.Failed++
			failures = append(failures, fmt.Errorf("save filler context for %s: %w", candidate.ClipHash, err))
			continue
		}
		r.settled(key)
		result.Updated++
	}
	return result, errors.Join(failures...)
}
