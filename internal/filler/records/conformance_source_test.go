package records

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/source"
)

// testFillerSources covers the persisted REMOTE source registry (§10, V33) on BOTH backends.
//
// The interesting assertions are the two that protect against silent data loss: a re-register
// must not reset "last fetched", and deleting a source must not take its clips with it.
func testFillerSources(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	ctx := context.Background()
	s := newStore(t)

	// ⚠ A FRESH install ships with fetchable sources (§10 V38c.8, migration 00034). Asserted here,
	// on BOTH backends, because a seed that lands on sqlite and not on postgres is exactly the
	// dialect drift this one-suite-two-backends rule exists to catch — and it would show up as
	// "filler mysteriously does nothing" on one deployment only.
	for _, want := range []struct{ id, label, uri string }{
		{"archive:classic_tv_commercials", "Classic TV Commercials", "classic_tv_commercials"},
		{"archive:vhscommercials", "Commercials From The Vault", "vhscommercials"},
		{"archive:tv_ads", "TV Ads", "tv_ads"},
	} {
		got, ok := findSource(t, s, want.id)
		if !ok {
			t.Fatalf("a fresh store is missing the seeded source %q — a new install cannot fetch", want.id)
		}
		// ⚠ The LABEL is human-readable. `vhscommercials` is not a name an operator recognises,
		// and the row renders the label above the target.
		if got.Label != want.label {
			t.Errorf("%s label = %q, want %q", want.id, got.Label, want.label)
		}
		if got.URI != want.uri {
			t.Errorf("%s uri = %q, want %q", want.id, got.URI, want.uri)
		}
		if !got.Enabled {
			t.Errorf("%s seeded switched OFF — it would sit in the UI doing nothing", want.id)
		}
		// ⚠ Fetchable, which is the whole point: `folder` and `library` are SCANNED, so before
		// this seed a fresh install had no source it could download from at all.
		if !got.Fetchable() {
			t.Errorf("%s is not fetchable — the seed exists so a new install CAN fetch", want.id)
		}
		// ⚠ EMPTY licence, and that is correct rather than missing data. All three declare none,
		// and §10 defines empty as UNKNOWN — never "public domain". A reassuring default here
		// would have Loomarr asserting a legal fact nobody checked.
		if got.License != "" {
			t.Errorf("%s licence = %q, want empty (unknown, NOT public domain)", want.id, got.License)
		}
	}

	// ⚠ YouTube seeds PRESENT BUT EMPTY: the row is the operator's own channel or playlist prompt.
	// Recommended channels arrive as separate curated rows, switched off (decision 0045). The empty
	// uri also fails `Fetchable()`, which keeps the row out of every pull plan until it is filled
	// in; without that, approval would hand `Ingest` an empty string.
	if yt, ok := findSource(t, s, "youtube"); !ok {
		t.Error("a fresh store is missing the YouTube row — the mock draws it, unconfigured")
	} else {
		if yt.URI != "" {
			t.Errorf("youtube seeded with uri %q — Loomarr must not recommend a playlist", yt.URI)
		}
		if yt.Fetchable() {
			t.Error("an unconfigured youtube row is fetchable — a pull would ingest an empty string")
		}
	}

	created := time.Now().UTC().Truncate(time.Second)
	src := FillerSource{
		// Enabled explicitly: a Go bool zero-values to false, so a literal that omits it
		// describes a source that is switched OFF. Real add paths go through
		// NewFillerSource for exactly that reason.
		Enabled: true,
		// ⚠ NOT `classic_tv_commercials` — that is a SEEDED row now (00034), and 00032's unique
		// index on (kind, uri) correctly refuses a second row pointing at the same collection.
		// The fixture needs its own target; the index is doing its job.
		ID: "src-1", Kind: "archive", URI: "conformance_fixture_collection",
		Label:     "Classic TV commercials",
		License:   "https://creativecommons.org/licenses/by-nc-sa/4.0/",
		Geography: pod.Geography{Country: "US"},
		// ⚠ Only ~8% of archive items declare a licence, so the empty case below is the
		// common one — both are covered.
		CreatedAt: created,
	}
	if err := s.UpsertFillerSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	unlicensed := FillerSource{ID: "src-2", Kind: "archive", URI: "vintage_ads", CreatedAt: created.Add(time.Second)}
	if err := s.UpsertFillerSource(ctx, unlicensed); err != nil {
		t.Fatal(err)
	}

	all, err := s.ListFillerSources(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// ⚠ V37: the list is no longer empty on a fresh store. Migration 00029 materialises the two
	// CONFIG-BACKED singletons (`folder`, `library`) so the flat list can still say "you could
	// set up a drop-folder but have not" — §10's own answer to "why is my catalog empty?", which
	// a table of things-that-exist otherwise cannot express. So this suite asserts on the rows it
	// added, BY ID, rather than by position in the whole list.
	byID := map[string]FillerSource{}
	for _, f := range all {
		byID[f.ID] = f
	}
	for _, want := range []string{"folder", "library"} {
		if _, ok := byID[want]; !ok {
			t.Fatalf("singleton row %q missing — a fresh store must be able to say 'not configured'", want)
		}
	}
	if byID["folder"].URI != "" {
		t.Errorf("seeded folder URI = %q, want empty (= not configured, never a guessed path)", byID["folder"].URI)
	}

	// Ordering is still oldest-first and still explicit — an unordered list reshuffles between
	// reads on Postgres and the Sources tab's rows would move under the pointer. Checked over the
	// two rows this test added rather than the whole list, whose head is now seeded.
	//
	// ⚠ Filtered by ID, not by KIND. `Kind == "archive"` was unambiguous while every archive row
	// came from this test; migration 00034 seeds three of them, so the kind filter started
	// collecting the seed too and the count assertion below failed for the right reason.
	wanted := map[string]bool{"src-1": true, "src-2": true}
	var added []FillerSource
	for _, f := range all {
		if wanted[f.ID] {
			added = append(added, f)
		}
	}
	if len(added) != 2 {
		t.Fatalf("listed %d of this test's own sources, want 2", len(added))
	}
	if added[0].ID != "src-1" || added[1].ID != "src-2" {
		t.Errorf("order = %s,%s; want src-1,src-2 (oldest first)", added[0].ID, added[1].ID)
	}
	if added[0].License != src.License {
		t.Errorf("licence = %q, want %q", added[0].License, src.License)
	}
	if added[0].Geography != src.Geography {
		t.Errorf("source geography = %+v, want %+v", added[0].Geography, src.Geography)
	}
	if err := s.SetFillerSourceGeography(ctx, "src-1", pod.Geography{Country: "ca"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := findSource(t, s, "src-1"); got.Geography != (pod.Geography{Country: "CA"}) {
		t.Errorf("updated source geography = %+v", got.Geography)
	}
	if added[1].License != "" {
		t.Errorf("unlicensed source has licence %q, want empty (= unknown)", added[1].License)
	}
	if !added[0].LastFetchedAt.IsZero() {
		t.Errorf("a never-fetched source has LastFetchedAt %v, want zero", added[0].LastFetchedAt)
	}
	// ⚠ THE invariant the flat model has to carry itself (§10), MOVED in V38c from the kind to
	// the TARGET. 00029 allowed exactly one folder row; 00032 allows many, because commercials
	// living in two places is ordinary and V37 gave it no expression.
	//
	// What must still be impossible is ONE folder appearing as TWO rows — a stale row disagreeing
	// with another about the same directory, which is the precedence question 00023 refused to
	// have. So a DISTINCT path is accepted and a DUPLICATE path is refused, by the database
	// rather than by a Go guard the next caller forgets.
	second := FillerSource{ID: "folder-2", Kind: "folder", URI: "/other", Enabled: true, CreatedAt: created}
	if err := s.UpsertFillerSource(ctx, second); err != nil {
		t.Errorf("a second DISTINCT folder was refused (%v) — V38c allows many watched folders", err)
	}
	dup := FillerSource{ID: "folder-3", Kind: "folder", URI: "/other", Enabled: true, CreatedAt: created}
	if err := s.UpsertFillerSource(ctx, dup); err == nil {
		t.Error("a DUPLICATE folder path was accepted — one directory must not appear as two rows")
	}

	// ⚠ THE three-state encoding (§10 V38c). `nil` = inherit the global, `0` = never fetch this
	// source, `N` = every N seconds. They cannot collapse: `filler.fetch.every = 0` already means
	// "off", so a non-nullable column would make "unset" and "never" the same value and read as
	// "every existing source is switched off" on upgrade — 00026's mistake exactly.
	never, every900 := 0, 900
	if err := s.SetFillerSourceFetchPolicy(ctx, "src-2", &never, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFillerSourceFetchPolicy(ctx, "folder-2", &every900, &every900); err != nil {
		t.Fatal(err)
	}
	policies, err := s.ListFillerSources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byPolicyID := map[string]FillerSource{}
	for _, f := range policies {
		byPolicyID[f.ID] = f
	}
	// src-1 was never given a policy: nil, and it must resolve to the global.
	if got := byPolicyID["src-1"]; got.FetchEverySeconds != nil {
		t.Errorf("src-1 override = %v, want nil (inherit)", *got.FetchEverySeconds)
	} else if d, ok := got.FetchEvery(time.Hour); !ok || d != time.Hour {
		t.Errorf("an un-overridden source resolved to (%v, %v), want the global hour", d, ok)
	}
	// src-2 was set to 0 = NEVER. ⚠ It must NOT read as "inherit" — that is the collapse.
	if got := byPolicyID["src-2"]; got.FetchEverySeconds == nil {
		t.Error("a 0 override round-tripped as NULL — 'never' collapsed into 'inherit'")
	} else if _, ok := got.FetchEvery(time.Hour); ok {
		t.Error("a 0 override resolved to a poll interval — 0 must mean NEVER")
	}
	if got := byPolicyID["folder-2"]; got.FetchEverySeconds == nil || *got.FetchEverySeconds != 900 {
		t.Errorf("folder-2 override did not round-trip: %v", got.FetchEverySeconds)
	} else if d, _ := got.FetchEvery(time.Hour); d != 900*time.Second {
		t.Errorf("resolved to %v, want 15m from the override rather than the global", d)
	}
	// Clearing goes back to inherit — a real operator action ("stop treating this specially").
	if err := s.SetFillerSourceFetchPolicy(ctx, "src-2", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := findSource(t, s, "src-2"); got.FetchEverySeconds != nil {
		t.Error("clearing an override did not return the source to inherit")
	}

	// ⚠ Two BLANK-uri rows must both survive. A seeded-but-unconfigured row carries no target —
	// that is how "you could set up a drop-folder but have not" is expressed (§10) — and a plain
	// unique index rather than a partial one would allow only ONE blank row across the table,
	// so a fresh install could not have both an unconfigured folder and an unconfigured library.
	for _, blank := range []FillerSource{
		{ID: "blank-a", Kind: "folder", URI: "", Enabled: true, CreatedAt: created},
		{ID: "blank-b", Kind: "library", URI: "", Enabled: true, CreatedAt: created},
	} {
		if err := s.UpsertFillerSource(ctx, blank); err != nil {
			t.Errorf("an unconfigured %s row was refused (%v) — 'not configured' must stay expressible",
				blank.Kind, err)
		}
	}

	// Fetch stamps.
	fetched := created.Add(time.Hour)
	if err := s.MarkFillerSourceFetched(ctx, "src-1", fetched); err != nil {
		t.Fatal(err)
	}
	if !src1(t, s).LastFetchedAt.Equal(fetched) {
		t.Errorf("LastFetchedAt = %v, want %v", src1(t, s).LastFetchedAt, fetched)
	}
	checked := fetched.Add(30 * time.Minute)
	claimAt, leaseUntil := fetched.Add(10*time.Minute), fetched.Add(40*time.Minute)
	claimed, err := s.ClaimFillerSourceCheck(ctx, "src-1", time.Time{}, claimAt, leaseUntil)
	if err != nil || !claimed {
		t.Fatalf("first source check claim = %v, %v", claimed, err)
	}
	if claimed, err := s.ClaimFillerSourceCheck(ctx, "src-1", time.Time{}, claimAt, leaseUntil); err != nil || claimed {
		t.Fatalf("overlapping source check claim = %v, %v, want false/nil", claimed, err)
	}
	if err := s.CompleteFillerSourceCheck(ctx, "src-1", leaseUntil.Add(time.Second), acquisition.SourceCheckCompletion{CheckedAt: checked}); !errors.Is(err, acquisition.ErrSourceCheckClaimLost) {
		t.Fatalf("stale source check completion = %v, want claim lost", err)
	}
	if err := s.CompleteFillerSourceCheck(ctx, "src-1", leaseUntil, acquisition.SourceCheckCompletion{CheckedAt: checked}); err != nil {
		t.Fatal(err)
	}
	if !src1(t, s).LastCheckedAt.Equal(checked) {
		t.Errorf("LastCheckedAt = %v, want %v", src1(t, s).LastCheckedAt, checked)
	}
	if !src1(t, s).LastFetchedAt.Equal(fetched) {
		t.Errorf("marking a check changed LastFetchedAt to %v, want %v", src1(t, s).LastFetchedAt, fetched)
	}

	// A provider failure is durably recorded and releases the claim into bounded backoff. The
	// next successful completion clears it.
	failedClaimAt, failedLease := checked.Add(time.Hour), checked.Add(90*time.Minute)
	claimed, err = s.ClaimFillerSourceCheck(ctx, "src-1", checked, failedClaimAt, failedLease)
	if err != nil || !claimed {
		t.Fatalf("failure source check claim = %v, %v", claimed, err)
	}
	retryAt := failedClaimAt.Add(5 * time.Minute)
	if err := s.FailFillerSourceCheck(ctx, "src-1", failedLease, retryAt); err != nil {
		t.Fatal(err)
	}
	failedSource := src1(t, s)
	if failedSource.CheckFailureCount != 1 || !failedSource.CheckRetryAt.Equal(retryAt) || !failedSource.CheckLeaseUntil.IsZero() {
		t.Fatalf("durable source failure state = %+v", failedSource)
	}
	retryLease := retryAt.Add(30 * time.Minute)
	claimed, err = s.ClaimFillerSourceCheck(ctx, "src-1", checked, retryAt, retryLease)
	if err != nil || !claimed {
		t.Fatalf("retry source check claim = %v, %v", claimed, err)
	}
	checked = retryAt.Add(time.Minute)
	if err := s.CompleteFillerSourceCheck(ctx, "src-1", retryLease, acquisition.SourceCheckCompletion{CheckedAt: checked}); err != nil {
		t.Fatal(err)
	}
	recoveredSource := src1(t, s)
	if recoveredSource.CheckFailureCount != 0 || !recoveredSource.CheckRetryAt.IsZero() {
		t.Fatalf("successful source check did not clear backoff: %+v", recoveredSource)
	}

	// ⚠ THE assertion this table's ON CONFLICT clause exists for. Re-registering a source
	// (an operator fixing its label) knows nothing about fetches; if last_fetched_at joined
	// the DO UPDATE list, a working source would silently look like it had never run.
	relabelled := src
	relabelled.Label = "Renamed"
	if err := s.UpsertFillerSource(ctx, relabelled); err != nil {
		t.Fatal(err)
	}
	if src1(t, s).Label != "Renamed" {
		t.Errorf("label = %q, want Renamed", src1(t, s).Label)
	}
	if !src1(t, s).LastFetchedAt.Equal(fetched) {
		t.Errorf("re-registering reset LastFetchedAt to %v — it must survive an upsert", src1(t, s).LastFetchedAt)
	}
	if !src1(t, s).LastCheckedAt.Equal(checked) {
		t.Errorf("re-registering reset LastCheckedAt to %v — it must survive an upsert", src1(t, s).LastCheckedAt)
	}

	// The Sources tab's on/off switch (V35). Two properties, each a claim the switch's own
	// copy makes to the operator.
	if !src1(t, s).Enabled {
		t.Error("source is not enabled — a registered source must be on until switched off")
	}
	if err := s.SetFillerSourceEnabled(ctx, "src-1", false); err != nil {
		t.Fatal(err)
	}
	if src1(t, s).Enabled {
		t.Error("source still enabled after being switched off")
	}

	// 1. ⚠ Disabling is NOT deleting. The row keeps its licence and its fetch history, which
	//    is what makes switching it back on restore what was there instead of starting over.
	if src1(t, s).License != src.License {
		t.Errorf("licence lost on disable: %q", src1(t, s).License)
	}
	if !src1(t, s).LastFetchedAt.Equal(fetched) {
		t.Error("fetch history lost on disable — the row was rewritten rather than updated")
	}

	// 2. ⚠ A re-register must not flip the switch back. `UpsertFillerSource` deliberately omits
	//    `enabled` from its DO UPDATE list, for the same reason last_fetched_at is omitted: a
	//    caller fixing a label knows nothing about the switch, and a Go bool zero-values to
	//    FALSE, so writing it would silently disable a source behind the operator's back. The
	//    first draft of V35 had exactly that bug.
	reRegistered := src
	reRegistered.Label = "Renamed again"
	reRegistered.Enabled = true // what a caller who does not know about the switch would send
	if err := s.UpsertFillerSource(ctx, reRegistered); err != nil {
		t.Fatal(err)
	}
	if src1(t, s).Enabled {
		t.Error("re-registering re-enabled a disabled source — the switch is not the upsert's business")
	}
	if src1(t, s).Label != "Renamed again" {
		t.Errorf("label = %q, want the re-registered one", src1(t, s).Label)
	}

	// Put it back on, so the delete assertions below run against the normal state.
	if err := s.SetFillerSourceEnabled(ctx, "src-1", true); err != nil {
		t.Fatal(err)
	}

	// ⚠ Deleting a source must NOT delete its clips: they are real files already tagged and
	// possibly pinned into a channel, and forgetting where something came from is not a
	// reason to throw it away.
	if err := s.UpsertClip(ctx, Clip{Clip: clips.Clip{
		Hash: "from-src-1.mp4",
		Path: "from-src-1.mp4", Name: "From src 1", Role: clips.Commercial, DurationMs: 30000,
		Source: "archive", License: src.License,
	}, UpdatedAt: created}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFillerSource(ctx, "src-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetClip(ctx, "from-src-1.mp4"); err != nil {
		t.Errorf("deleting a source removed its clip: %v", err)
	}
	if _, ok := findSource(t, s, "src-1"); ok {
		t.Error("after delete, src-1 is still listed")
	}

	// An unknown id is ErrNotFound on both write paths, so a caller cannot believe it
	// recorded something.
	if err := s.DeleteFillerSource(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete unknown = %v, want ErrNotFound", err)
	}
	if err := s.MarkFillerSourceFetched(ctx, "nope", fetched); !errors.Is(err, ErrNotFound) {
		t.Errorf("mark unknown fetched = %v, want ErrNotFound", err)
	}
	if err := s.SetFillerSourceEnabled(ctx, "nope", false); !errors.Is(err, ErrNotFound) {
		t.Errorf("set enabled on unknown = %v, want ErrNotFound", err)
	}

	// Restart durability is part of the scheduler contract, not merely a same-process read.
	// Persist all three timing facts plus a source override, close the production store, reopen
	// the same database, and prove the next process sees the exact state on both SQL backends.
	restartSource := NewFillerSource("restart-policy", "youtube", "https://www.youtube.com/@restart/videos", "Restart policy", created)
	if err := s.UpsertFillerSource(ctx, restartSource); err != nil {
		t.Fatal(err)
	}
	restartEvery, restartMax := 12*60*60, 7
	if err := s.SetFillerSourceFetchPolicy(ctx, restartSource.ID, &restartEvery, &restartMax); err != nil {
		t.Fatal(err)
	}
	restartChecked := created.Add(12 * time.Hour)
	restartLease := restartChecked.Add(-time.Minute)
	claimed, err = s.ClaimFillerSourceCheck(ctx, restartSource.ID, time.Time{}, restartChecked.Add(-2*time.Minute), restartLease)
	if err != nil || !claimed {
		t.Fatalf("restart source success claim = %v, %v", claimed, err)
	}
	if err := s.CompleteFillerSourceCheck(ctx, restartSource.ID, restartLease, acquisition.SourceCheckCompletion{
		CheckedAt: restartChecked,
		Checkpoint: source.Checkpoint{
			Cursor: "video-10", PendingWatermark: "video-1", Watermark: "prior-video",
		},
		ReplaceOutcomes: true,
		Outcomes: source.Outcomes{
			source.OutcomeQueued:      3,
			source.OutcomeTooLong:     12,
			source.OutcomeUnavailable: 2,
		},
	}); err != nil {
		t.Fatal(err)
	}
	continuedAt := restartChecked.Add(time.Minute)
	continuedLease := continuedAt.Add(30 * time.Minute)
	claimed, err = s.ClaimFillerSourceCheck(ctx, restartSource.ID, restartChecked, continuedAt, continuedLease)
	if err != nil || !claimed {
		t.Fatalf("continuation source check claim = %v, %v", claimed, err)
	}
	if err := s.CompleteFillerSourceCheck(ctx, restartSource.ID, continuedLease, acquisition.SourceCheckCompletion{
		CheckedAt:  continuedAt,
		Checkpoint: source.Checkpoint{Watermark: "video-1"},
		Outcomes:   source.Outcomes{source.OutcomeTooShort: 2},
	}); err != nil {
		t.Fatal(err)
	}
	restartChecked = continuedAt
	continuedSource, _ := findSource(t, s, restartSource.ID)
	if continuedSource.LastCheckSummary[source.OutcomeQueued] != 3 ||
		continuedSource.LastCheckSummary[source.OutcomeTooShort] != 2 ||
		continuedSource.ScanCheckpoint != (source.Checkpoint{Watermark: "video-1"}) {
		t.Fatalf("continued source summary/checkpoint = %+v / %+v", continuedSource.LastCheckSummary, continuedSource.ScanCheckpoint)
	}
	failureAt := restartChecked.Add(time.Hour)
	failureLease := failureAt.Add(30 * time.Minute)
	claimed, err = s.ClaimFillerSourceCheck(ctx, restartSource.ID, restartChecked, failureAt, failureLease)
	if err != nil || !claimed {
		t.Fatalf("restart source failure claim = %v, %v", claimed, err)
	}
	restartRetry := failureAt.Add(5 * time.Minute)
	if err := s.FailFillerSourceCheck(ctx, restartSource.ID, failureLease, restartRetry); err != nil {
		t.Fatal(err)
	}

	reopened := restartConformanceStore(t, s)
	restarted, ok := findSource(t, reopened, restartSource.ID)
	if !ok {
		_ = reopened.Close()
		t.Fatal("source check state disappeared across store restart")
	}
	if restarted.FetchEverySeconds == nil || *restarted.FetchEverySeconds != restartEvery ||
		restarted.FetchMaxPerRun == nil || *restarted.FetchMaxPerRun != restartMax ||
		!restarted.LastCheckedAt.Equal(restartChecked) || restarted.CheckFailureCount != 1 ||
		!restarted.CheckRetryAt.Equal(restartRetry) || !restarted.CheckLeaseUntil.IsZero() ||
		restarted.ScanCheckpoint != (source.Checkpoint{Watermark: "video-1"}) ||
		restarted.LastCheckSummary[source.OutcomeQueued] != 3 ||
		restarted.LastCheckSummary[source.OutcomeTooShort] != 2 ||
		restarted.LastCheckSummary[source.OutcomeTooLong] != 12 ||
		restarted.LastCheckSummary[source.OutcomeUnavailable] != 2 {
		_ = reopened.Close()
		t.Fatalf("source policy/check state after restart = %+v", restarted)
	}
	newSweepAt, newSweepLease := restartRetry, restartRetry.Add(30*time.Minute)
	claimed, err = reopened.ClaimFillerSourceCheck(ctx, restartSource.ID, restartChecked, newSweepAt, newSweepLease)
	if err != nil || !claimed {
		_ = reopened.Close()
		t.Fatalf("new sweep claim after restart = %v, %v", claimed, err)
	}
	if err := reopened.CompleteFillerSourceCheck(ctx, restartSource.ID, newSweepLease, acquisition.SourceCheckCompletion{
		CheckedAt: newSweepAt, Checkpoint: source.Checkpoint{Watermark: "new-video"},
		ReplaceOutcomes: true,
		Outcomes:        source.Outcomes{source.OutcomeLive: 1},
	}); err != nil {
		_ = reopened.Close()
		t.Fatal(err)
	}
	replaced, _ := findSource(t, reopened, restartSource.ID)
	if len(replaced.LastCheckSummary) != 1 || replaced.LastCheckSummary[source.OutcomeLive] != 1 {
		_ = reopened.Close()
		t.Fatalf("new sweep outcomes = %+v, want only live:1", replaced.LastCheckSummary)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

// testFillerSourceWaiting covers the items a check leaves: they are recorded with its checkpoint and
// come back whole, one left again takes its newest listing, one taken is dropped, and they go with
// their source.
func testFillerSourceWaiting(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	ctx, s, at := t.Context(), newStore(t), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, id := range []string{"one", "two"} {
		if err := s.UpsertFillerSource(ctx, NewFillerSource(id, "archive", "coll-"+id, id, at)); err != nil {
			t.Fatal(err)
		}
	}
	complete := func(id string, completion acquisition.SourceCheckCompletion) {
		t.Helper()
		src, _ := findSource(t, s, id)
		at = at.Add(time.Hour)
		lease := at.Add(time.Minute)
		if claimed, err := s.ClaimFillerSourceCheck(ctx, id, src.LastCheckedAt, at, lease); err != nil || !claimed {
			t.Fatalf("claim %s = %v, %v", id, claimed, err)
		}
		completion.CheckedAt = at
		if err := s.CompleteFillerSourceCheck(ctx, id, lease, completion); err != nil {
			t.Fatal(err)
		}
	}
	waiting := func(id string, want ...source.Item) {
		t.Helper()
		got, err := s.ListFillerSourceWaiting(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s has waiting %+v, want %+v", id, got, want)
		}
	}

	full := source.Item{
		ID: "a", URL: "https://example.invalid/a", Title: "Fizzo “advert” 1984", Description: "Two\nlines",
		License: "cc0", ObservedYear: 1984, PublishedAt: "2020-01-02", DurationMS: 30_000, Height: 480, Station: "WAAA",
	}
	bare := source.Item{ID: "b", URL: "https://example.invalid/b"}
	waiting("one")
	complete("one", acquisition.SourceCheckCompletion{
		Waiting: []source.Item{bare, full}, Outcomes: source.Outcomes{source.OutcomeWaiting: 2},
	})
	complete("two", acquisition.SourceCheckCompletion{Waiting: []source.Item{bare}})
	waiting("one", full, bare)
	if src, _ := findSource(t, s, "one"); src.LastCheckSummary[source.OutcomeWaiting] != 2 {
		t.Fatalf("summary = %v, want two waiting", src.LastCheckSummary)
	}

	bare.Title, bare.Station = "Named since", "WBBB"
	complete("one", acquisition.SourceCheckCompletion{Taken: []string{"a", "never waited"}, Waiting: []source.Item{bare}})
	waiting("one", bare)

	if err := s.DeleteFillerSource(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	waiting("one")
	waiting("two", source.Item{ID: "b", URL: "https://example.invalid/b"})
}

// testFillerProviderPolicy protects the master-switch contract through the store's public seam on
// both SQL adapters. A provider pause changes effective acquisition policy without rewriting the
// operator's child choices, so resuming restores the exact mix that existed before the pause.
func testFillerProviderPolicy(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	ctx := context.Background()
	s := newStore(t)

	providers, err := s.ListFillerProviders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !providerEnabled(providers, "archive") || !providerEnabled(providers, "youtube") {
		t.Fatalf("fresh provider policy = %+v, want archive and youtube enabled", providers)
	}

	if err := s.UpsertFillerSource(ctx, NewFillerSource("provider-policy-on", "archive", "provider_policy_on", "On", time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	off := NewFillerSource("provider-policy-off", "archive", "provider_policy_off", "Off", time.Now().UTC().Add(time.Second))
	if err := s.UpsertFillerSource(ctx, off); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFillerSourceEnabled(ctx, off.ID, false); err != nil {
		t.Fatal(err)
	}

	if err := s.SetFillerProviderEnabled(ctx, "archive", false); err != nil {
		t.Fatal(err)
	}
	sources, err := s.ListFillerSources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]FillerSource, len(sources))
	for _, source := range sources {
		byID[source.ID] = source
	}
	if !byID["provider-policy-on"].Enabled || byID["provider-policy-on"].EffectiveEnabled() {
		t.Errorf("enabled child while provider paused = %+v, want choice retained but effective state off", byID["provider-policy-on"])
	}
	if byID["provider-policy-off"].Enabled || byID["provider-policy-off"].EffectiveEnabled() {
		t.Errorf("disabled child while provider paused = %+v, want child and effective state off", byID["provider-policy-off"])
	}

	if err := s.SetFillerProviderEnabled(ctx, "archive", true); err != nil {
		t.Fatal(err)
	}
	sources, err = s.ListFillerSources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID = make(map[string]FillerSource, len(sources))
	for _, source := range sources {
		byID[source.ID] = source
	}
	if !byID["provider-policy-on"].EffectiveEnabled() {
		t.Error("resuming archive did not restore its previously enabled child")
	}
	if byID["provider-policy-off"].EffectiveEnabled() {
		t.Error("resuming archive enabled a child the operator had left off")
	}
	if err := s.SetFillerProviderEnabled(ctx, "not-a-provider", false); !errors.Is(err, ErrNotFound) {
		t.Errorf("set unknown provider = %v, want ErrNotFound", err)
	}
}

func providerEnabled(providers []FillerProvider, kind string) bool {
	for _, provider := range providers {
		if provider.Kind == kind {
			return provider.Enabled
		}
	}
	return false
}

// testSeededDefaultSources covers what migration 00034 puts in a FRESH store, on BOTH backends
// (§10 V38c.8).
//
// ⚠ **This is the ONLY test that may depend on the seeded set.** Every other suite clears it —
// `newFillerServer` in internal/api does so explicitly — because eleven tests phrased as absolute
// counts ("want 1", "unconfigured") went red the moment the migration landed, none of them wrong
// about the behaviour they described. Concentrating the dependency here means the next change to
// the seed breaks exactly one test, and it breaks the one whose job is to notice.
//
// ⚠ It runs on both dialects because the seed is HAND-DUPLICATED per backend — two nearly
// identical SQL files, differing in `unixepoch()` vs its Postgres spelling. That is precisely the
// shape that drifts: a row added to one file and forgotten in the other produces a Postgres
// install that silently ships fewer sources than a SQLite one, and no single-dialect test can see
// it.
func testSeededDefaultSources(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)

	all, err := s.ListFillerSources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]FillerSource{}
	for _, f := range all {
		byID[f.ID] = f
	}

	// The three VERIFIED archive collections (checked against the live API 2026-08-03 — five
	// plausible-looking identifiers returned zero items, which is why this list is short).
	for _, want := range []struct{ id, label string }{
		{"archive:classic_tv_commercials", "Classic TV Commercials"},
		{"archive:vhscommercials", "Commercials From The Vault"},
		{"archive:tv_ads", "TV Ads"},
	} {
		got, ok := byID[want.id]
		if !ok {
			t.Errorf("%s is missing — a fresh install must have something it can fetch", want.id)
			continue
		}
		if !got.Enabled {
			t.Errorf("%s is disabled; the seeded defaults are on so filler works on day one", want.id)
		}
		if !got.Fetchable() {
			t.Errorf("%s is not fetchable — a scanned-only default would leave the install stuck", want.id)
		}
		// ⚠ A human-readable name, not the identifier. `vhscommercials` is not something an
		// operator recognises in the Sources list.
		if got.Label != want.label {
			t.Errorf("%s label = %q, want %q", want.id, got.Label, want.label)
		}
		// ⚠ EMPTY licence, deliberately. ~92% of archive items declare none and §10 defines empty
		// as UNKNOWN, never "public domain" — a reassuring default here would have Loomarr
		// asserting a legal fact nobody checked.
		if got.License != "" {
			t.Errorf("%s license = %q, want empty (unknown) — absence carries no permission",
				want.id, got.License)
		}
	}

	// ⚠ The YouTube row is present but has NO target, and that is the design rather than an
	// oversight: it prompts for the operator's own playlist, while recommended channels are separate
	// curated rows (decision 0045). An empty uri also keeps the row out of every pull plan on its own,
	// because Fetchable() requires one.
	yt, ok := byID["youtube"]
	if !ok {
		t.Fatal("the youtube row is missing — the mock draws it as a present, empty prompt")
	}
	if yt.URI != "" {
		t.Errorf("youtube uri = %q, want empty — seeding a target IS the recommendation §10 forbids",
			yt.URI)
	}
	if yt.Fetchable() {
		t.Error("the empty youtube row is fetchable; it must not reach the ingest job until someone fills it in")
	}
}
