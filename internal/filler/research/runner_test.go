package research

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type runnerRepository struct {
	adapter string
	version string
	reports []Report
}

func (r *runnerRepository) ListCandidates(_ context.Context, _, _, adapter, version string, _ int) ([]Candidate, error) {
	r.adapter, r.version = adapter, version
	return []Candidate{{ClipHash: "hash", Name: "Twirlpop Classic Commercial", SourceID: "archive:classic", InputRevision: 1}}, nil
}

func (r *runnerRepository) SaveReport(_ context.Context, report Report) error {
	r.reports = append(r.reports, report)
	return nil
}

func (r *runnerRepository) PromoteStoredCountries(context.Context, int) (int, error) { return 0, nil }

func TestRunnerSelectsCandidatesWithTheConfiguredRetrieverIdentity(t *testing.T) {
	at := time.Unix(200, 0).UTC()
	wiki := scriptedRetriever{adapter: "mediawiki", version: "v2", packet: researchPacket()}
	archive := scriptedRetriever{adapter: "archive-search", version: "v1", err: context.DeadlineExceeded}
	retriever, err := NewFederated(wiki, archive)
	if err != nil {
		t.Fatal(err)
	}
	repository := &runnerRepository{}
	provider := &fixtureProvider{content: `{"decade":1970,"countryCode":"US","country":"United States","confidence":70,"explanation":"Likely campaign context.","citationIds":[1]}`}
	runner := NewRunner(repository, New(retriever, provider, "fixture", "model", func() time.Time { return at }),
		func(_ context.Context, candidate Candidate) (Input, error) {
			return Input{Title: candidate.Name, SourceKind: "archive"}, nil
		}, func() int { return 1 })
	result, err := runner.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if repository.adapter != "federated" || repository.version != "federated-v1:mediawiki:v2+archive-search:v1" {
		t.Fatalf("candidate identity = %s/%s", repository.adapter, repository.version)
	}
	if result.Considered != 1 || result.Updated != 1 || len(repository.reports) != 1 {
		t.Fatalf("result=%+v reports=%+v", result, repository.reports)
	}
}

// listRepository lists its clips oldest first, without those that have a report, up to the limit it
// is asked for: what the store does.
type listRepository struct {
	runnerRepository
	clips []Candidate
}

func (r *listRepository) ListCandidates(_ context.Context, _, _, _, _ string, limit int) ([]Candidate, error) {
	var out []Candidate
	for _, clip := range r.clips {
		if len(out) == limit {
			break
		}
		if !slices.ContainsFunc(r.reports, func(report Report) bool { return report.ClipHash == clip.ClipHash }) {
			out = append(out, clip)
		}
	}
	return out, nil
}

// knowingRetriever finds evidence only for the clips it knows, and records every lookup.
type knowingRetriever struct {
	known   map[string]bool
	lookups []string
}

func (r *knowingRetriever) Identity() (string, string) { return "mediawiki", "v2" }
func (r *knowingRetriever) Retrieve(_ context.Context, lookup Lookup) (Packet, error) {
	r.lookups = append(r.lookups, lookup.ClipHash)
	if !r.known[lookup.ClipHash] {
		return Packet{}, errors.New("no attributable results")
	}
	return researchPacket(), nil
}

func retryRunner(clips []Candidate, limit int, known ...string) (*Runner, *listRepository, *knowingRetriever, *time.Time) {
	now := time.Unix(1_000_000, 0).UTC()
	repository := &listRepository{clips: clips}
	retriever := &knowingRetriever{known: map[string]bool{}}
	for _, hash := range known {
		retriever.known[hash] = true
	}
	provider := &fixtureProvider{content: `{"decade":1970,"countryCode":"US","country":"United States","confidence":70,"explanation":"Likely campaign context.","citationIds":[1]}`}
	runner := NewRunner(repository, New(retriever, provider, "fixture", "model", func() time.Time { return now }),
		func(_ context.Context, candidate Candidate) (Input, error) {
			return Input{Title: candidate.Name, SourceKind: "archive"}, nil
		}, func() int { return limit })
	return runner, repository, retriever, &now
}

func clip(hash string) Candidate {
	return Candidate{ClipHash: hash, Name: "Twirlpop " + hash, SourceID: "archive:" + hash, InputRevision: 1}
}

// A clip no source knows is looked up a handful of times on its first day and once a day after it,
// although the runner is asked every eight minutes.
func TestRunnerSpacesOutTheLookupsOfAClipNoSourceKnows(t *testing.T) {
	runner, _, retriever, now := retryRunner([]Candidate{clip("unknown")}, 3)
	start := *now
	var days [4]int
	for ; now.Sub(start) < 4*24*time.Hour; *now = now.Add(8 * time.Minute) {
		before := len(retriever.lookups)
		_, _ = runner.Run(t.Context())
		days[int(now.Sub(start)/(24*time.Hour))] += len(retriever.lookups) - before
	}
	if days[0] < 4 || days[0] > 8 {
		t.Errorf("lookups on the first day = %d, want a few, soon after one another", days[0])
	}
	for day, n := range days[1:] {
		if n > 1 {
			t.Errorf("lookups on day %d = %d, want at most one", day+2, n)
		}
	}
	if total := days[1] + days[2] + days[3]; total == 0 {
		t.Error("the clip is never looked up again")
	}
}

// Clips that keep missing are the oldest in the list. They must not fill every run.
func TestRunnerReachesTheClipsBehindOnesThatKeepMissing(t *testing.T) {
	runner, repository, _, now := retryRunner(
		[]Candidate{clip("miss-1"), clip("miss-2"), clip("found")}, 2, "found")
	if result, err := runner.Run(t.Context()); err == nil || result.Failed != 2 || result.Considered != 2 {
		t.Fatalf("first run = %+v, %v; want both misses", result, err)
	}
	*now = now.Add(8 * time.Minute)
	result, err := runner.Run(t.Context())
	if err != nil || result.Considered != 1 || result.Updated != 1 {
		t.Fatalf("second run = %+v, %v; want only the clip behind them", result, err)
	}
	if len(repository.reports) != 1 || repository.reports[0].ClipHash != "found" {
		t.Fatalf("reports = %+v", repository.reports)
	}
}

// New evidence about a clip changes its revision, which is a new question.
func TestRunnerLooksUpAChangedClipWithoutWaiting(t *testing.T) {
	runner, repository, retriever, now := retryRunner([]Candidate{clip("clip")}, 1)
	_, _ = runner.Run(t.Context())
	*now = now.Add(time.Minute)
	_, _ = runner.Run(t.Context())
	if len(retriever.lookups) != 1 {
		t.Fatalf("lookups = %d before the clip changed, want 1", len(retriever.lookups))
	}
	repository.clips[0].InputRevision = 2
	retriever.known["clip"] = true
	if result, err := runner.Run(t.Context()); err != nil || result.Updated != 1 {
		t.Fatalf("run after the change = %+v, %v; want a report", result, err)
	}
}

// A run that is cut short, by a shutdown or the job's time limit, is not a miss.
func TestRunnerRetriesAClipWhoseRunWasCutShort(t *testing.T) {
	runner, _, retriever, now := retryRunner([]Candidate{clip("clip")}, 1)
	ctx, cancel := context.WithCancel(t.Context())
	load := runner.load
	runner.load = func(lctx context.Context, candidate Candidate) (Input, error) {
		cancel()
		return load(lctx, candidate)
	}
	_, _ = runner.Run(ctx)
	runner.load = load
	retriever.known["clip"] = true
	*now = now.Add(time.Minute)
	if result, err := runner.Run(t.Context()); err != nil || result.Updated != 1 {
		t.Fatalf("next run = %+v, %v; want a report", result, err)
	}
}
