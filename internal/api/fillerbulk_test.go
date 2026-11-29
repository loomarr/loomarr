package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/enrichment"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

type bulkBody struct {
	Updated int `json:"updated"`
	Missing int `json:"missing"`
}

func postBulk(t *testing.T, srv, path, body, token string) (*http.Response, bulkBody) {
	t.Helper()
	res := sourceReq(t, http.MethodPost, srv+path, body, token)
	var b bulkBody
	if res.StatusCode == http.StatusOK {
		if err := json.NewDecoder(res.Body).Decode(&b); err != nil {
			t.Fatal(err)
		}
	}
	return res, b
}

func listPaths(t *testing.T, st store.Store, f clipstore.ClipFilter) []string {
	t.Helper()
	clips, err := st.ListClips(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(clips))
	for _, c := range clips {
		out = append(out, c.Path)
	}
	return out
}

// The bulk bar has three INDEPENDENT dropdowns. Setting only the audience must not blank the era
// an operator (or the tagger) already established.
func TestBulkTagFiller_OmittedFieldsAreLeftAlone(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	putClip(t, st, clips.Clip{
		Path: "a.mp4", Name: "a.mp4", Role: clips.Commercial, DurationMs: 30_000,
		Era: 1992, Audience: clips.General, Category: "cars",
	})

	res, body := postBulk(t, srv.URL, "/v1/filler/bulk/tag",
		`{"hashes":["`+clipHashFor("a.mp4")+`"],"audience":"kids"}`, adminToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if body.Updated != 1 {
		t.Errorf("updated = %d, want 1", body.Updated)
	}

	got, err := st.GetClip(context.Background(), clipHashFor("a.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Audience != clips.Kids {
		t.Errorf("audience = %q, want kids", got.Audience)
	}
	if got.Era != 1992 || got.Category != "cars" {
		t.Errorf("era/category = %d/%q — an omitted field was blanked", got.Era, got.Category)
	}
	states, err := st.ListFillerEnrichment(context.Background(), clipHashFor("a.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || states[0].Axis != enrichment.AxisAudience ||
		states[0].Evidence.Kind != enrichment.EvidenceOperator || states[0].Value.Text != "kids" {
		t.Fatalf("bulk operator evidence = %+v", states)
	}
}

// A selection made minutes ago races a re-scan. Failing the whole batch for one stale row would
// be worse than applying the rest, so a missing clip is counted rather than fatal.
func TestBulkTagFiller_CountsMissingRatherThanFailing(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	putClip(t, st, clips.Clip{Path: "a.mp4", Name: "a.mp4", Role: clips.Commercial, DurationMs: 30_000})

	_, body := postBulk(t, srv.URL, "/v1/filler/bulk/tag",
		`{"hashes":["`+clipHashFor("a.mp4")+`","`+clipHashFor("gone.mp4")+`"],"tags":["toys"]}`, adminToken)

	if body.Updated != 1 || body.Missing != 1 {
		t.Errorf("updated/missing = %d/%d, want 1/1", body.Updated, body.Missing)
	}
}

// Each clip's edit is all or nothing. A batch that fails on its second clip keeps the whole of the
// first clip's edit and none of the second's.
func TestBulkTagFiller_AFailingClipIsLeftUntouched(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	ctx := context.Background()
	for _, path := range []string{"a.mp4", "b.mp4"} {
		putClip(t, st, clips.Clip{
			Path: path, Name: path, Role: clips.Commercial, DurationMs: 30_000,
			Era: 1992, Audience: clips.General, Category: "cars",
		})
	}
	first, second := clipHashFor("a.mp4"), clipHashFor("b.mp4")
	// The audience evidence is written after the second clip's tags, classification and era evidence.
	if _, err := store.HandleOf(st).ExecContext(ctx,
		`CREATE TRIGGER fail_audience BEFORE INSERT ON filler_enrichment_axes
		 WHEN NEW.clip_hash = '`+second+`' AND NEW.axis = 'audience'
		 BEGIN SELECT RAISE(ABORT, 'injected'); END`); err != nil {
		t.Fatal(err)
	}

	res, _ := postBulk(t, srv.URL, "/v1/filler/bulk/tag",
		`{"hashes":["`+first+`","`+second+`"],"era":1995,"audience":"kids","tags":["toys"]}`, adminToken)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", res.StatusCode)
	}

	for _, want := range []struct {
		hash     string
		era      int
		audience clips.Audience
		category string
		evidence int
	}{
		// Era, audience and one state for each taxonomy axis.
		{first, 1995, clips.Kids, "toys", 2 + len(enrichment.TaxonomyAxes())},
		{second, 1992, clips.General, "cars", 0},
	} {
		got, err := st.GetClip(ctx, want.hash)
		if err != nil {
			t.Fatal(err)
		}
		if got.Era != want.era || got.Audience != want.audience || got.Category != want.category {
			t.Errorf("%s = %d/%q/%q, want %d/%q/%q", got.Path, got.Era, got.Audience, got.Category,
				want.era, want.audience, want.category)
		}
		states, err := st.ListFillerEnrichment(ctx, want.hash)
		if err != nil {
			t.Fatal(err)
		}
		if len(states) != want.evidence {
			t.Errorf("%s has %d evidence rows, want %d: %+v", got.Path, len(states), want.evidence, states)
		}
		for _, state := range states {
			if state.Evidence.Reference != "operator.bulk_clip_edit" {
				t.Errorf("%s evidence reference = %q", got.Path, state.Evidence.Reference)
			}
		}
	}
}

// Removing hides the clip from the catalog. The file is NOT touched — nothing in Loomarr deletes
// an operator's media — and the row survives so a restore can put it back.
func TestBulkRemoveFiller_HidesTheClipButKeepsTheRow(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	putClip(t, st, clips.Clip{Path: "a.mp4", Name: "a.mp4", Role: clips.Commercial, DurationMs: 30_000})
	putClip(t, st, clips.Clip{Path: "b.mp4", Name: "b.mp4", Role: clips.Commercial, DurationMs: 30_000})

	res, body := postBulk(t, srv.URL, "/v1/filler/bulk/remove", `{"hashes":["`+clipHashFor("a.mp4")+`"]}`, adminToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if body.Updated != 1 {
		t.Errorf("updated = %d, want 1", body.Updated)
	}

	if got := listPaths(t, st, clipstore.ClipFilter{}); len(got) != 1 || got[0] != "b.mp4" {
		t.Errorf("catalog = %v, want only b.mp4", got)
	}
	// The row is still there, which is what makes restore possible and what makes the
	// tombstone survive a re-scan.
	if got := listPaths(t, st, clipstore.ClipFilter{IncludeRemoved: true}); len(got) != 2 {
		t.Errorf("with IncludeRemoved = %v, want both rows", got)
	}
}

// ⚠ THE property a row DELETE cannot give. `clips` is a synced cache, so the next scan finds the
// file still on disk and upserts it. If the tombstone rode along in that upsert it would reset to
// zero and the clip would silently reappear — the operator's removal quietly undone.
func TestBulkRemoveFiller_SurvivesAReScan(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	ctx := context.Background()
	putClip(t, st, clips.Clip{Path: "a.mp4", Name: "a.mp4", Role: clips.Commercial, DurationMs: 30_000})
	postBulk(t, srv.URL, "/v1/filler/bulk/remove", `{"hashes":["`+clipHashFor("a.mp4")+`"]}`, adminToken)

	// Exactly what a scan does when it finds the file again: upsert the row from the
	// filesystem's view, which knows nothing about the tombstone.
	// ⚠ Carries the same HASH as the seeded row, or this upsert inserts a SECOND clip instead of
	// updating the tombstoned one — and the test would pass for the wrong reason (the tombstone
	// survives because nothing touched it). Identity is the hash since V38c.
	if err := st.UpsertClip(ctx, clipstore.Clip{
		Clip:      clips.Clip{Hash: clipHashFor("a.mp4"), Path: "a.mp4", Name: "a.mp4", Role: clips.Commercial, DurationMs: 30_000},
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	if got := listPaths(t, st, clipstore.ClipFilter{}); len(got) != 0 {
		t.Errorf("catalog = %v after a re-scan — the removal was silently undone", got)
	}
}

// Restore is the same write with the zero time, so undo cannot drift from removal.
func TestBulkRemoveFiller_RestorePutsItBack(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	putClip(t, st, clips.Clip{Path: "a.mp4", Name: "a.mp4", Role: clips.Commercial, DurationMs: 30_000})
	postBulk(t, srv.URL, "/v1/filler/bulk/remove", `{"hashes":["`+clipHashFor("a.mp4")+`"]}`, adminToken)
	if got := listPaths(t, st, clipstore.ClipFilter{}); len(got) != 0 {
		t.Fatalf("setup: clip not removed, catalog = %v", got)
	}

	postBulk(t, srv.URL, "/v1/filler/bulk/remove",
		`{"hashes":["`+clipHashFor("a.mp4")+`"],"restore":true}`, adminToken)

	if got := listPaths(t, st, clipstore.ClipFilter{}); len(got) != 1 {
		t.Errorf("catalog = %v after restore, want the clip back", got)
	}
}

// §19 negatives: both routes edit the catalog.
func TestFillerBulkRoutes_RequireAdmin(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	putClip(t, st, clips.Clip{Path: "a.mp4", Name: "a.mp4", Role: clips.Commercial, DurationMs: 30_000})

	for _, path := range []string{"/v1/filler/bulk/tag", "/v1/filler/bulk/remove"} {
		body := `{"hashes":["` + clipHashFor("a.mp4") + `"],"tags":["toys"]}`
		if res, _ := postBulk(t, srv.URL, path, body, ""); res.StatusCode == http.StatusOK {
			t.Errorf("%s succeeded with no credential", path)
		}
	}
	if got := listPaths(t, st, clipstore.ClipFilter{}); len(got) != 1 {
		t.Errorf("an unauthenticated caller changed the catalog: %v", got)
	}
}
