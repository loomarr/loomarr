package records

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/taxonomy"
	"github.com/loomarr/loomarr/internal/platform/store"
)

// testTaxonomy pins the V45a taxonomy store: the default forest is seeded on open, tagging a clip
// expands to denormalised rollups, and re-tagging REPLACES (never accumulates) leaves while rollups
// track the current graph.
func testTaxonomy(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()

	// ⚠ Seeded on open: a fresh store already has the default forest (the boot seeder ran in Open).
	taxa, err := s.ListTaxa(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(taxa) < 40 {
		t.Fatalf("taxonomy not seeded on open: %d taxa, want the default forest (~55)", len(taxa))
	}
	forest := taxonomy.New(taxa)
	if _, ok := forest.Get("beer"); !ok {
		t.Fatal("seeded forest missing 'beer' — the seed did not load from SeedForest")
	}
	for _, hash := range []string{"clipA", "clipB"} {
		c := sampleClip(hash, hash+".mp4", clips.Commercial, 0, "", "")
		c.Held = true
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}

	// Tag a clip `beer` → the denormalised set must be beer(leaf) + alcohol + drinks (rollups).
	if err := s.SetClipTags(ctx, "clipA", []string{"beer"}); err != nil {
		t.Fatal(err)
	}
	full, _ := s.GetClipTags(ctx, "clipA", false)
	assertSet(t, "clipA full tags", full, []string{"alcohol", "beer", "drinks"})
	leaves, _ := s.GetClipTags(ctx, "clipA", true)
	assertSet(t, "clipA leaves", leaves, []string{"beer"})

	// Two leaves sharing an ancestor: beer + spirits → alcohol/drinks stored ONCE (as rollups).
	if err := s.SetClipTags(ctx, "clipB", []string{"beer", "spirits", "beer"}); err != nil {
		t.Fatal(err)
	}
	full, _ = s.GetClipTags(ctx, "clipB", false)
	assertSet(t, "clipB full tags", full, []string{"alcohol", "beer", "drinks", "spirits"})

	// ⚠ The READ PATH loads Tags (§10 V45a): a real clip row, tagged, must come back from GetClip and
	// ListClips with its full leaf+rollup set in Clip.Tags — the batched attachTags load. Without this
	// the whole pod/DTO layer would read empty tags off every clip. Seed an actual clip (the tag rows
	// above are bare taxon rows with no clip); tag it; read it back both ways.
	realClip := Clip{UpdatedAt: now}
	realClip.Hash = "clipReal"
	realClip.Path = "cr/clipReal.mp4"
	realClip.Name = "Real"
	realClip.Role = clips.Commercial
	realClip.DurationMs = 30000
	if err := s.UpsertClip(ctx, realClip); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClipTags(ctx, "clipReal", []string{"beer"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetClip(ctx, "clipReal")
	if err != nil {
		t.Fatal(err)
	}
	assertSet(t, "GetClip loads Tags (full rollup set)", got.Tags, []string{"alcohol", "beer", "drinks"})
	assertSet(t, "GetClip loads only authored AssertedTags", got.AssertedTags, []string{"beer"})
	listed, err := s.ListClips(ctx, ClipFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, c := range listed {
		if c.Hash == "clipReal" {
			found = true
			assertSet(t, "ListClips loads Tags (full rollup set)", c.Tags, []string{"alcohol", "beer", "drinks"})
			assertSet(t, "ListClips loads only authored AssertedTags", c.AssertedTags, []string{"beer"})
		}
	}
	if !found {
		t.Error("clipReal missing from ListClips")
	}

	// ⚠ Re-tag REPLACES, never accumulates: clipA re-tagged `cereal` must lose beer/alcohol/drinks and
	// gain cereal/food — not keep the old alcohol lineage.
	if err := s.SetClipTags(ctx, "clipA", []string{"cereal"}); err != nil {
		t.Fatal(err)
	}
	full, _ = s.GetClipTags(ctx, "clipA", false)
	assertSet(t, "clipA after re-tag", full, []string{"cereal", "food"})
	if err := s.SetClipTags(ctx, "clipA", []string{"taxonomy-changed-under-editor"}); !errors.Is(err, ErrTaxonConflict) {
		t.Fatalf("retag with missing current taxon = %v, want ErrTaxonConflict", err)
	}
	full, _ = s.GetClipTags(ctx, "clipA", false)
	assertSet(t, "rejected retag preserves prior generation", full, []string{"cereal", "food"})
	clipA, err := s.GetClip(ctx, "clipA")
	if err != nil || clipA.Category != "cereal" {
		t.Fatalf("rejected retag category = %q, err=%v; want cereal", clipA.Category, err)
	}

	// Operator edit: add a taxon; it must appear in ListTaxa (the CRUD path).
	if err := s.ApplyTaxonomyEdit(ctx, TaxonomyEdit{Create: true, Taxon: taxonomy.Taxon{Slug: "energy-drink", Label: "Energy drink", Parent: "drinks", Axis: taxonomy.AxisProduct}}, now); err != nil {
		t.Fatal(err)
	}
	taxa2, _ := s.ListTaxa(ctx)
	if _, ok := taxonomy.New(taxa2).Get("energy-drink"); !ok {
		t.Error("ApplyTaxonomyEdit did not persist the new taxon")
	}

	// Invalid graph edits are rejected atomically: a cross-axis parent must change neither the row
	// nor the closure/rollups the catalog is matching against.
	bad := taxonomy.Taxon{Slug: "energy-drink", Label: "Energy drink", Parent: "promo", Axis: taxonomy.AxisProduct}
	if err := s.ApplyTaxonomyEdit(ctx, TaxonomyEdit{Slug: bad.Slug, Taxon: bad}, now); !errors.Is(err, taxonomy.ErrInvalidForest) {
		t.Fatalf("cross-axis edit = %v, want ErrInvalidForest", err)
	}
	if got, _ := taxonomy.New(mustList(t, s, ctx)).Get("energy-drink"); got.Parent != "drinks" {
		t.Errorf("rejected edit changed parent to %q, want drinks", got.Parent)
	}

	// Concurrent editors must serialize around the WHOLE graph generation. Postgres otherwise lets
	// both requests validate the same snapshot, then interleave their closure replacement so one
	// newly-added node has no ancestry. SQLite serializes writes itself; the same test pins both.
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	for _, slug := range []string{"sports-drink", "sparkling-water"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errCh <- s.ApplyTaxonomyEdit(ctx, TaxonomyEdit{Create: true, Taxon: taxonomy.Taxon{
				Slug: slug, Label: slug, Parent: "drinks", Axis: taxonomy.AxisProduct,
			}}, now)
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent taxonomy edit: %v", err)
		}
	}
	concurrentForest := taxonomy.New(mustList(t, s, ctx))
	sqls := store.HandleOf(s)
	if sqls == nil {
		t.Fatalf("taxonomy conformance store = %T, want a SQL store", s)
	}
	for _, slug := range []string{"sports-drink", "sparkling-water"} {
		if got := concurrentForest.Ancestors(slug); len(got) != 1 || got[0] != "drinks" {
			t.Errorf("concurrent taxon %q ancestors = %v, want [drinks]", slug, got)
		}
		var closureRows int
		if err := sqls.QueryRowContext(ctx, sqls.Rebind(
			`SELECT COUNT(*) FROM taxa_closure WHERE ancestor = ? AND descendant = ?`), "drinks", slug).Scan(&closureRows); err != nil {
			t.Fatal(err)
		}
		if closureRows != 1 {
			t.Errorf("concurrent taxon %q closure rows = %d, want drinks ancestor committed atomically", slug, closureRows)
		}
	}

	// A used asserted taxon cannot be deleted: vocabulary cleanup may not erase library knowledge.
	if err := s.ApplyTaxonomyEdit(ctx, TaxonomyEdit{Delete: true, Slug: "beer"}, now); !errors.Is(err, ErrTaxonConflict) {
		t.Fatalf("delete asserted beer = %v, want ErrTaxonConflict", err)
	}
	usage, err := s.TaxonomyUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if usage.TotalClips != 1 || usage.TaggedClips != 1 {
		t.Errorf("taxonomy coverage = %d total/%d tagged, want 1/1", usage.TotalClips, usage.TaggedClips)
	}
	if got := usage.ByTaxon["beer"]; got.Asserted != 1 || got.Matched != 1 {
		t.Errorf("beer usage = %+v, want asserted=1 matched=1", got)
	}
	if got := usage.ByTaxon["beer"].Stored; got != 2 {
		t.Errorf("beer stored assignments = %d, want 2 including the non-playable fixture", got)
	}
	if got := usage.ByTaxon["drinks"]; got.Asserted != 0 || got.Matched != 1 {
		t.Errorf("drinks usage = %+v, want asserted=0 matched=1", got)
	}

	// Preview uses the same prospective-graph validation as commit but does not mutate it. It counts
	// distinct stored assertions across the affected subtree, separately identifies playable clips
	// that may change channel fit, and explains resolver behavior changes.
	beer, ok := taxonomy.New(mustList(t, s, ctx)).Get("beer")
	if !ok {
		t.Fatal("seed taxonomy has no beer taxon")
	}
	beer.Synonyms = append(beer.Synonyms, "pint")
	impact, err := s.PreviewTaxonomyEdit(ctx, TaxonomyEdit{Slug: beer.Slug, Taxon: beer})
	if err != nil {
		t.Fatal(err)
	}
	if impact.DirectStoredClips != 2 || impact.DescendantStoredClips != 0 || impact.AffectedStoredClips != 2 {
		t.Errorf("beer preview stored impact = direct %d/descendant %d/affected %d, want 2/0/2", impact.DirectStoredClips, impact.DescendantStoredClips, impact.AffectedStoredClips)
	}
	if len(impact.PlayableClipHashes) != 0 {
		t.Errorf("resolver-only preview playable hashes = %v, want none because eligibility is unchanged", impact.PlayableClipHashes)
	}
	assertSet(t, "beer preview added resolver terms", impact.ResolverTermsAdded, []string{"pint"})
	if len(impact.ResolverTermsRemoved) != 0 {
		t.Errorf("beer preview removed resolver terms = %v, want none", impact.ResolverTermsRemoved)
	}
	if liveBeer, _ := taxonomy.New(mustList(t, s, ctx)).Get("beer"); len(liveBeer.Synonyms) == len(beer.Synonyms) {
		t.Error("PreviewTaxonomyEdit mutated the live graph")
	}

	alcoholImpact, err := s.PreviewTaxonomyEdit(ctx, TaxonomyEdit{Delete: true, Slug: "alcohol"})
	if err != nil {
		t.Fatal(err)
	}
	if alcoholImpact.DirectStoredClips != 0 || alcoholImpact.DescendantStoredClips != 2 || alcoholImpact.AffectedStoredClips != 2 {
		t.Errorf("alcohol delete impact = direct %d/descendant %d/affected %d, want 0/2/2", alcoholImpact.DirectStoredClips, alcoholImpact.DescendantStoredClips, alcoholImpact.AffectedStoredClips)
	}
	gotDescendants := make([]string, 0, len(alcoholImpact.Descendants))
	for _, descendant := range alcoholImpact.Descendants {
		gotDescendants = append(gotDescendants, descendant.Slug)
	}
	assertSet(t, "alcohol descendants", gotDescendants, []string{"beer", "spirits"})
	if _, err := s.PreviewTaxonomyEdit(ctx, TaxonomyEdit{Slug: "beer", Taxon: taxonomy.Taxon{Slug: "beer", Label: "Beer", Parent: "promo", Axis: taxonomy.AxisProduct}}); !errors.Is(err, taxonomy.ErrInvalidForest) {
		t.Fatalf("invalid taxonomy preview = %v, want ErrInvalidForest", err)
	}
	if usage.ByAxis[taxonomy.AxisProduct] != 1 || usage.ByAxis[taxonomy.AxisFormat] != 0 {
		t.Errorf("axis coverage product=%d format=%d, want 1/0 unique playable clips", usage.ByAxis[taxonomy.AxisProduct], usage.ByAxis[taxonomy.AxisFormat])
	}

	// `category` is a compatibility shadow consumed by pod matching. A graph edit that moves an
	// asserted node off the product axis must clear it in the SAME transaction as the graph and
	// rollups, or the catalog and scheduler disagree about what the clip is.
	shadowTaxon := taxonomy.Taxon{Slug: "shadow-product", Label: "Shadow product", Axis: taxonomy.AxisProduct}
	if err := s.ApplyTaxonomyEdit(ctx, TaxonomyEdit{Create: true, Taxon: shadowTaxon}, now); err != nil {
		t.Fatal(err)
	}
	shadowClip := Clip{Clip: clipAt("shadow.mp4", "Shadow", clips.Commercial, 30_000), UpdatedAt: now}
	if err := s.UpsertClip(ctx, shadowClip); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClipTags(ctx, shadowClip.Hash, []string{shadowTaxon.Slug}); err != nil {
		t.Fatal(err)
	}
	beforeShadow, err := s.GetClip(ctx, shadowClip.Hash)
	if err != nil || beforeShadow.Category != shadowTaxon.Slug {
		t.Fatalf("per-clip taxonomy write category = %q, err=%v; want %q", beforeShadow.Category, err, shadowTaxon.Slug)
	}
	shadowTaxon.Axis = taxonomy.AxisFormat
	if err := s.ApplyTaxonomyEdit(ctx, TaxonomyEdit{Slug: shadowTaxon.Slug, Taxon: shadowTaxon}, now); err != nil {
		t.Fatal(err)
	}
	gotShadow, err := s.GetClip(ctx, shadowClip.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if gotShadow.Category != "" || len(gotShadow.AssertedTags) != 1 || gotShadow.AssertedTags[0] != shadowTaxon.Slug {
		t.Errorf("axis edit left category/assertions = %q / %v, want empty / [%s]", gotShadow.Category, gotShadow.AssertedTags, shadowTaxon.Slug)
	}

	testAtomicTaxonomyEdit(t, s, ctx, now)
}

// testAtomicTaxonomyEdit pins the V55 contract: changing the graph re-derives every affected
// clip's rollups before the semantic edit returns. There is no second public rebuild operation or
// scheduled repair job that can expose two vocabulary generations.
func testAtomicTaxonomyEdit(t *testing.T, s Combined, ctx context.Context, now time.Time) {
	// Insert an intermediate parent above cereal. clipA already asserts cereal, so the graph edit
	// itself must add breakfast to that existing clip while preserving its direct assertion.
	if err := s.ApplyTaxonomyEdit(ctx, TaxonomyEdit{Create: true, Taxon: taxonomy.Taxon{
		Slug: "breakfast", Label: "Breakfast", Parent: "food", Axis: taxonomy.AxisProduct,
	}}, now); err != nil {
		t.Fatal(err)
	}
	cereal, ok := taxonomy.New(mustList(t, s, ctx)).Get("cereal")
	if !ok {
		t.Fatal("seed taxonomy has no cereal taxon")
	}
	cereal.Parent = "breakfast"
	if err := s.ApplyTaxonomyEdit(ctx, TaxonomyEdit{Slug: cereal.Slug, Taxon: cereal}, now); err != nil {
		t.Fatal(err)
	}
	fullA, _ := s.GetClipTags(ctx, "clipA", false)
	assertSet(t, "graph edit atomically reindexes existing clip", fullA, []string{"cereal", "breakfast", "food"})
	leavesA, _ := s.GetClipTags(ctx, "clipA", true)
	assertSet(t, "graph edit preserves asserted leaves", leavesA, []string{"cereal"})

	// ⚠ A graph edit updates existing clip lineages. Insert a taxon BETWEEN an existing leaf and its
	// parent, so the rollup set genuinely changes. `pilsner` under a new `ale-family` under `beer`.
	if err := s.ApplyTaxonomyEdit(ctx, TaxonomyEdit{Create: true, Taxon: taxonomy.Taxon{Slug: "ale-family", Label: "Ale family", Parent: "beer", Axis: taxonomy.AxisProduct}}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyTaxonomyEdit(ctx, TaxonomyEdit{Create: true, Taxon: taxonomy.Taxon{Slug: "pilsner", Label: "Pilsner", Parent: "ale-family", Axis: taxonomy.AxisProduct}}, now); err != nil {
		t.Fatal(err)
	}
	clipC := sampleClip("clipC", "clipC.mp4", clips.Commercial, 0, "", "")
	clipC.Held = true
	if err := s.UpsertClip(ctx, clipC); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClipTags(ctx, "clipC", []string{"pilsner"}); err != nil {
		t.Fatal(err)
	}
	// With the ale-family hop present: pilsner → ale-family → beer → alcohol → drinks.
	afterC, _ := s.GetClipTags(ctx, "clipC", false)
	assertSet(t, "clipC rollups with ale-family hop", afterC, []string{"pilsner", "ale-family", "beer", "alcohol", "drinks"})

	// ⚠ DELETE the MIDDLE taxon: DeleteTaxon REPARENTS lager to the grandparent (beer), so the lineage
	// survives minus the removed level — it does NOT orphan lager or leave a phantom 'ale-family'
	// rollup. This is the "remove a middle category" behaviour, and the direction a stale closure OR a
	// dangling-parent Ancestors would get wrong.
	if err := s.ApplyTaxonomyEdit(ctx, TaxonomyEdit{Delete: true, Slug: "ale-family"}, now); err != nil {
		t.Fatal(err)
	}
	// Confirm the reparent landed at the graph level.
	if lg, ok := taxonomy.New(mustList(t, s, ctx)).Get("pilsner"); !ok || lg.Parent != "beer" {
		t.Fatalf("ApplyTaxonomyEdit did not reparent pilsner to beer: got parent %q (ok=%v)", lg.Parent, ok)
	}
	afterC, _ = s.GetClipTags(ctx, "clipC", false)
	// ale-family is GONE (reparented away, not a phantom ancestor); the rest of the lineage survives.
	assertSet(t, "clipC rollups after middle-taxon delete", afterC, []string{"pilsner", "beer", "alcohol", "drinks"})
	// pilsner itself (the asserted leaf) survives the graph edit.
	leavesC, _ := s.GetClipTags(ctx, "clipC", true)
	assertSet(t, "clipC leaf survives ancestor deletion", leavesC, []string{"pilsner"})
}
