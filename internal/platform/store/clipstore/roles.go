package clipstore

import (
	"context"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/station"
	"github.com/loomarr/loomarr/internal/filler/taxonomy"
	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/defects"
	"github.com/loomarr/loomarr/internal/platform/holidayvocab"
)

// The roles below name the filler and media records (taxonomy, station, creative, defects, clips)
// in their signatures, so they sit beside the Store that implements them. The aggregate store
// embeds them without importing those domains.

// ClipTaxonomyStore is the operator-editable tag vocabulary and each clip's denormalised tags
// (§10 V45a), with the holiday and broadcast-station directories that share it.
type ClipTaxonomyStore interface {
	// ListTaxa returns the whole taxonomy graph (axis-then-slug order).
	ListTaxa(ctx context.Context) ([]taxonomy.Taxon, error)
	// ApplyTaxonomyEdit is the ONE operator-edit path. It validates the prospective graph and commits
	// the row edit, closure rebuild, and catalog rollup rebuild atomically. Callers never choreograph
	// those derived writes themselves.
	ApplyTaxonomyEdit(ctx context.Context, edit TaxonomyEdit, at time.Time) error
	// PreviewTaxonomyEdit validates the same prospective graph and reports the stored/playable
	// library facts whose derived taxonomy meaning may change, without mutating the graph.
	PreviewTaxonomyEdit(ctx context.Context, edit TaxonomyEdit) (TaxonomyEditImpact, error)
	// ListHolidays returns every stored holiday definition in display order (#2030). Each owns the
	// seasonal taxon of its id; ApplyTaxonomyEdit keeps the two one-to-one.
	ListHolidays(ctx context.Context) ([]holidayvocab.Holiday, error)
	// ListBroadcastStations returns the shipped broadcast station directory (#2060) with each
	// station's dated call signs. Boot seeds it; nothing else writes it.
	ListBroadcastStations(ctx context.Context) ([]station.Station, error)
	// SeedTaxonomy writes the default forest only when `taxa` is empty — idempotent, run at boot.
	SeedTaxonomy(ctx context.Context, seed []taxonomy.Taxon, at time.Time) error
	// SetClipTags REPLACES one clip's asserted tags and derives its rollups from the store's current
	// graph in the same transaction. Callers never supply a graph snapshot. Category is derived on read.
	SetClipTags(ctx context.Context, clipHash string, leaves []string) error
	GetClipTags(ctx context.Context, clipHash string, leavesOnly bool) ([]string, error)
	// TaxonomyUsage is the library-accounting read model: playable overall/per-axis coverage plus
	// direct and descendant counts for every taxon. It is computed over the whole catalog, never a UI page.
	TaxonomyUsage(ctx context.Context) (TaxonomyUsage, error)
}

// ClipVariantStore is creative identity's durable state (#2033): the persisted fingerprints, the
// copies folded into their survivor, linked variants, and the identities of copies that lost.
type ClipVariantStore interface {
	// ListClipFingerprints/UpsertClipFingerprint own the creative-fingerprint cache used by creative
	// identity and compilation de-duplication. Reads batch the catalog by exact algorithm; corrupt
	// rows are omitted with an error so valid siblings remain reusable and the bad row is recomputed.
	ListClipFingerprints(ctx context.Context, algorithm string) (map[string]creative.Fingerprint, error)
	UpsertClipFingerprint(ctx context.Context, clipHash, algorithm string, fp creative.Fingerprint) error
	MergeInferiorCopy(ctx context.Context, c InferiorCopy) error
	LinkClipVariants(ctx context.Context, a, b string) error
	ListClipVariants(ctx context.Context) (map[string][]string, error)
	InferiorCopyHashes(ctx context.Context) (map[string]bool, error)
	// ListRetiredCopies is every copy merged away or retired by the defect floor by then, whose files
	// upkeep sets aside.
	ListRetiredCopies(ctx context.Context, by time.Time) ([]string, error)
}

// ClipDefectStore is the defect floor's state (#2034, #2036): each clip's latest measurement and
// verdict, the maintainer's labels on them, and the enforcement that retires a failing copy.
type ClipDefectStore interface {
	// ReplaceAiringClip re-keys a clip that stayed on air through its re-encode, and records the
	// defect verdict its new bytes earned before the switch, in one transaction (#2121).
	ReplaceAiringClip(ctx context.Context, oldHash string, c Clip, defects defects.Record) error
	// UpsertClipDefects/ListClipDefects own the per-clip record. Corrupt rows are omitted with an
	// error so they are measured again.
	UpsertClipDefects(ctx context.Context, r defects.Record) error
	ListClipDefects(ctx context.Context) (map[string]defects.Record, error)
	GetClipDefects(ctx context.Context, clipHash string) (defects.Record, bool, error)
	// SetClipDefectLabel/ListClipDefectLabels own the maintainer's labels on those records, which
	// the household report scores the floor against (#2034 step 4c). Upserting a record keeps its
	// label; dropping the record drops it.
	SetClipDefectLabel(ctx context.Context, clipHash string, label defects.Label, at time.Time) error
	ListClipDefectLabels(ctx context.Context) (map[string]ClipDefectLabel, error)
	// RetireDefectiveCopy and ListWantedCopies own enforcement (#2036): a copy that fails is
	// tombstoned and reaped, and the reaped failures are the ads wanting a better copy.
	RetireDefectiveCopy(ctx context.Context, hash string, at time.Time) error
	ListWantedCopies(ctx context.Context) ([]WantedCopy, error)
}

// ClipAiringReader reads the household's stored clip airings.
type ClipAiringReader interface {
	// FillerAirings returns the household's stored clip airings across every channel. A break's
	// snapshot is cut from them by pod.ExposuresBefore, so one read serves every break in a
	// window (#1420).
	FillerAirings(ctx context.Context) ([]clips.Airing, error)
}
