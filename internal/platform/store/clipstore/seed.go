package clipstore

import (
	"context"
	"time"

	"github.com/loomarr/loomarr/internal/filler/station"
	"github.com/loomarr/loomarr/internal/filler/taxonomy"
	"github.com/loomarr/loomarr/internal/platform/holidayvocab"
)

// SeedCatalog runs the catalog's idempotent boot seeds in the order their references require:
// the taxonomy, then its revisions, the holidays that point at taxa, the shipped broadcast
// stations, and last the taxonomy-derived projections. Each seed is guarded to no-op when already
// present, so it is safe on every open including test stores. The caller runs it after the
// migrations the seeds' tables come from.
func SeedCatalog(ctx context.Context, s *Store, at time.Time) error {
	if err := s.SeedTaxonomy(ctx, taxonomy.SeedForest(), at); err != nil {
		return err
	}
	if err := ConvergeTaxonomySeed(ctx, s, taxonomy.SeedRevisions(), at); err != nil {
		return err
	}
	// Holidays follow their taxa (a holiday row references its seasonal taxon), and the heal runs
	// last so a shipped holiday is stored dated before an orphan taxon could claim its slug undated.
	if err := ConvergeHolidaySeed(ctx, s, holidayvocab.SeedRevisions(), at); err != nil {
		return err
	}
	if err := HealUndatedHolidays(ctx, s, at); err != nil {
		return err
	}
	if err := ConvergeBroadcastStationSeed(ctx, s, station.SeedRevisions(), at); err != nil {
		return err
	}
	// ⚠ Rebuild every taxonomy-derived projection on open, unlike the seed's empty-guard. This is the
	// backstop for installs whose graph was edited by a release with non-atomic graph writes (V55 made
	// them atomic), and it heals restored/manual data without an operator task. The work is set-based
	// and commits under the same taxonomy lock as live edits, so another replica cannot observe or
	// interleave half a generation.
	taxa, err := s.ListTaxa(ctx)
	if err != nil {
		return err
	}
	return RebuildTaxonomyDerived(ctx, s, taxonomy.New(taxa))
}
