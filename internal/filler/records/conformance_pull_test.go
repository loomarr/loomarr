package records

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
)

// testFillerPulls covers the filler approval gate (§10 V35) on BOTH backends.
//
// The assertions that matter are the ones protecting the AUDIT: a decided pull is kept, and a
// dropped plan row is retained with its flag rather than removed. "We approved this" is only
// meaningful next to what was proposed.
func testFillerPulls(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	ctx := context.Background()
	s := newStore(t)
	saveMembers(t, s, "admin-2")
	created := time.Now().UTC().Truncate(time.Second)

	p := acquisition.Pull{
		ID: "pull_1", Title: "Top up the 1990s", Reason: "Saturday Mornings falls back to bumpers.",
		ProposedBy: "admin-1", Status: acquisition.PullPending, CreatedAt: created,
		Intent: acquisition.AcquisitionIntent{Version: acquisition.AcquisitionIntentVersion, EraStart: 1990, EraEnd: 1999, Count: 2},
		Plan: []acquisition.PullPlanRow{
			{SourceID: "classic", Provider: "archive", RemoteID: "ad-one", URL: "https://archive.org/details/ad-one", Tag: "1990s", Name: "Classic TV commercials", Why: "Era match", EstimateClips: 1},
			{SourceID: "psa", Provider: "archive", RemoteID: "psa-one", URL: "https://archive.org/details/psa-one", Tag: "psa", Name: "Public service", Why: "Filler variety", EstimateClips: 1},
		},
		Rejected: []acquisition.Decision{{Candidate: acquisition.Candidate{Identity: acquisition.RemoteIdentity{Provider: "archive", SourceID: "classic", RemoteID: "old"}, URL: "https://archive.org/details/old"}, Disposition: acquisition.CandidateAlreadyCatalogued, Detail: "already present"}},
		Sources:  []acquisition.AcquisitionSourceDecision{{SourceID: "classic", Provider: "archive", Disposition: acquisition.SourceEnumerated, CandidateCount: 2, Detail: "enumerated metadata"}},
	}
	if err := s.UpsertPull(ctx, p); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetPull(ctx, "pull_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Plan) != 2 || got.Plan[0].RemoteID != "ad-one" || got.Plan[0].EstimateClips != 1 {
		t.Errorf("plan did not round-trip: %+v", got.Plan)
	}
	if got.Intent.EraStart != 1990 || len(got.Rejected) != 1 || got.Rejected[0].Disposition != acquisition.CandidateAlreadyCatalogued || len(got.Sources) != 1 {
		t.Errorf("intent/evidence did not round-trip: %+v", got)
	}
	if !got.CreatedAt.Equal(created) {
		t.Errorf("CreatedAt = %v, want %v", got.CreatedAt, created)
	}
	// Pending means undecided, and that must be legible as a ZERO time rather than an epoch
	// date nobody meant.
	if !got.DecidedAt.IsZero() {
		t.Errorf("a pending pull has DecidedAt %v, want zero", got.DecidedAt)
	}
	if got.EstimatedClips() != 2 {
		t.Errorf("EstimatedClips = %d, want 2", got.EstimatedClips())
	}

	// Approve with one row dropped.
	decided := created.Add(time.Hour)
	got.Plan[1].Dropped = true
	got.Status = acquisition.PullApproved
	got.Note = "no local dealers"
	got.DecidedAt = decided
	got.DecidedBy = "admin-2"
	if err := s.UpsertPull(ctx, got); err != nil {
		t.Fatal(err)
	}

	after, err := s.GetPull(ctx, "pull_1")
	if err != nil {
		t.Fatal(err)
	}
	// ⚠ The dropped row is STILL THERE, flagged. Removing it would leave a record of what was
	// fetched with no record of what was declined, which is the half a reviewer needs.
	if len(after.Plan) != 2 {
		t.Fatalf("plan has %d rows after approval, want 2 — a dropped row must be retained", len(after.Plan))
	}
	if !after.Plan[1].Dropped {
		t.Error("the dropped flag did not persist")
	}
	if n := len(after.Committed()); n != 1 {
		t.Errorf("Committed() = %d rows, want 1", n)
	}
	if after.EstimatedClips() != 1 {
		t.Errorf("EstimatedClips after drop = %d, want 1", after.EstimatedClips())
	}
	if !after.DecidedAt.Equal(decided) || after.DecidedBy != "admin-2" || after.Note != "no local dealers" {
		t.Errorf("decision not recorded: %+v", after)
	}

	// Status filtering, and the fact that a decided pull is KEPT rather than deleted.
	if pending, err := s.ListPulls(ctx, acquisition.PullPending); err != nil || len(pending) != 0 {
		t.Errorf("pending = %d (%v), want 0", len(pending), err)
	}
	approved, err := s.ListPulls(ctx, acquisition.PullApproved)
	if err != nil || len(approved) != 1 {
		t.Fatalf("approved = %d (%v), want 1 — the history must survive the decision", len(approved), err)
	}
	if all, err := s.ListPulls(ctx, ""); err != nil || len(all) != 1 {
		t.Errorf("all = %d (%v), want 1", len(all), err)
	}

	if _, err := s.GetPull(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetPull unknown = %v, want ErrNotFound", err)
	}
}
