package records

import (
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/source"
)

// FillerProvider is persisted policy shared by every source of one remote kind.
type FillerProvider struct {
	Kind    string
	Enabled bool
}

// The persisted REMOTE filler-source registry (§10, V33).
//
// ⚠ **Remote sources only, and that boundary is the design.** V28 made `GET /v1/filler/sources`
// a READ-MODEL over config — three fixed rows for the drop-folder, the media-server library, and
// remote ingest — precisely so a row and a setting never compete to say where the folder is.
// That still holds. These rows describe the specific archive.org collections an operator ADDED,
// which carry state no setting can express: a licence, a last-fetch time, the fact that someone
// chose this one. On the Sources tab they nest UNDER the read-model's `remote` row.
//
// The alternative — one flat table seeded from `filler.dir` — was considered and dropped before
// it shipped: a table of things that EXIST cannot express "you could set up a library but have
// not", which is what the read-model's `configured:false` invitation is for.

// SwitchReason is why Loomarr switched a curated source on.
type SwitchReason string

const (
	// SwitchedForPlace covers a station near a current place (#2059 decision 10).
	SwitchedForPlace SwitchReason = "place"
	// SwitchedForChannels suits the household's channels, which let Loomarr choose sources (#5142).
	SwitchedForChannels SwitchReason = "channels"
	// switchedByOperator is a switch the operator set, which Loomarr leaves as it is. It is stored
	// beside the reasons and never reported as one.
	switchedByOperator SwitchReason = "operator"
)

// FillerSource is one registered remote source.
type FillerSource struct {
	// ID is stable and independent of URI, so re-pointing a source keeps its history.
	ID string
	// Kind discriminates the source type. "archive" today; the column exists so the next
	// one does not need a migration.
	Kind string
	// URI is the archive.org identifier or URL.
	URI string
	// Label is operator-facing; empty falls back to the URI at render time.
	Label string
	// License is what the source declared. ⚠ EMPTY MEANS UNKNOWN, never "public domain" —
	// ~92% of archive.org items declare none (667 of 8362 measured in classic_tv_commercials),
	// so absence is the common case and carries no permission.
	License string
	// LastFetchedAt is zero when never fetched, which renders as "never" rather than as an
	// epoch date nobody meant.
	LastFetchedAt time.Time
	// LastCheckedAt records a successful bounded source check even when nothing new was found.
	// Automatic-download due planning uses this fact; LastFetchedAt remains the narrower
	// provenance fact that at least one item was actually queued.
	LastCheckedAt time.Time
	// CheckFailureCount and CheckRetryAt retain provider-listing backoff across restarts.
	// CheckLeaseUntil is the atomic source-level claim shared by scheduled and manual checks.
	CheckFailureCount int
	CheckRetryAt      time.Time
	CheckLeaseUntil   time.Time
	// ScanCheckpoint and LastCheckSummary are the restart-safe automatic-acquisition read model.
	ScanCheckpoint   source.Checkpoint
	LastCheckSummary source.Outcomes
	// Waiting is how many items its checks have left for the day a channel is short of them.
	Waiting   int
	CreatedAt time.Time
	// Enabled is the Sources tab's on/off switch (V35). A disabled source is not scanned, not
	// searched and not downloaded from.
	//
	// ⚠ **Disabling is not deleting, and nothing here may blur that.** The row keeps its
	// licence and its fetch history, so switching it back on restores what was there. Clips it
	// already brought in are untouched either way — they are real files an operator may have
	// tagged and pinned.
	Enabled bool
	// ProviderEnabled is the provider-level half of effective acquisition policy. It is populated
	// by ListFillerSources for remote kinds and deliberately does not overwrite Enabled, which is
	// the operator's remembered choice for this exact target.
	ProviderEnabled bool
	// SwitchedOnFor is why Loomarr switched a curated source on, so Sources can say so. Empty for a
	// source that is off or that the operator switched on.
	SwitchedOnFor SwitchReason
	// FetchEverySeconds overrides `filler.fetch.every` for THIS source (§10 V38c). A busy archive
	// collection and a small playlist want different numbers, and one global figure serves
	// neither well.
	//
	// ⚠ **nil = inherit the global; 0 = NEVER auto-fetch this source.** They cannot share an
	// encoding, because 0 already means "off" for the global key — so a non-pointer int would
	// make "unset" and "never" the same value, and every existing source would read as switched
	// off on upgrade. That is 00026's mistake (a default chosen for new rows applied to old
	// ones), which is why the column is nullable and this field is a pointer.
	FetchEverySeconds *int
	// FetchMaxPerRun overrides `filler.fetch.max_per_run` for this source. nil = inherit.
	//
	// ⚠ 0 is meaningless here rather than meaningful — "fetch nothing per run" is what
	// FetchEverySeconds=0 says, and saying it twice invites the two to disagree. The API rejects
	// it; the store does not need to.
	FetchMaxPerRun *int
	// Geography is asserted source coverage: the country it serves (a source has no place).
	// Empty means unknown.
	Geography pod.Geography
}

// EffectiveEnabled is the one source-policy projection acquisition callers use. Local sources
// have no provider policy; remote sources require both their own and their provider's switches.
func (f FillerSource) EffectiveEnabled() bool {
	switch f.Kind {
	case "archive", "youtube":
		return f.Enabled && f.ProviderEnabled
	default:
		return f.Enabled
	}
}

// FetchEvery resolves this source's poll interval against the global default (§10 V38c).
//
// ⚠ Returns (interval, ok). `ok=false` means NEVER poll this source — distinct from "poll every
// zero seconds", which is what a bare int return would have to encode as. The two callers that
// matter (the fetcher's per-source decision, and the config disclosure's display) must not
// re-derive this three-state logic separately.
func (f FillerSource) FetchEvery(global time.Duration) (time.Duration, bool) {
	if f.FetchEverySeconds == nil {
		return global, global > 0
	}
	if *f.FetchEverySeconds <= 0 {
		return 0, false
	}
	return time.Duration(*f.FetchEverySeconds) * time.Second, true
}

// MaxPerRun resolves this source's per-run cap against the global default.
func (f FillerSource) MaxPerRun(global int) int {
	if f.FetchMaxPerRun == nil || *f.FetchMaxPerRun < 1 {
		return global
	}
	return *f.FetchMaxPerRun
}

// GeographicallyEligible reports whether this source may contribute to the target installation.
// An empty source value means "follow this installation", not "ask the operator to repeat the
// same location on every row". Candidate geography is still checked independently by the pull
// planner, so this inheritance cannot make missing or conflicting item evidence pass.
func (f FillerSource) GeographicallyEligible(target pod.Geography) bool {
	return pod.SourceGeographicallyEligible(f.EffectiveGeography(target), target)
}

// EffectiveGeography resolves where a source may FETCH for: its own assertion, or the
// installation's home geography when it asserts no country. It answers "may we pull from it",
// never "where did its clips air": clip enrichment reads only the declared Geography, because
// copying this inheritance into clips labelled British archive ads as US (#1670).
func (f FillerSource) EffectiveGeography(home pod.Geography) pod.Geography {
	coverage := pod.Geography{Country: f.Geography.Normalize().Country}
	if coverage.Country == "" {
		return pod.Geography{Country: home.Normalize().Country} // a source covers a country, never a place
	}
	return coverage
}

// ServesHome reports whether this source may fetch for the installation as configured: the
// installation names a country and the source serves it. Unlike GeographicallyEligible, which
// admits everything for an installation with no country, nothing is served before a location is set.
func (f FillerSource) ServesHome(home pod.Geography) bool {
	home = home.Normalize()
	return home.Country != "" && f.GeographicallyEligible(home)
}

// FetchPlan is this source as the fetcher schedules it — the one projection the fetch job and the
// Sources page's next-check time both read, so they cannot disagree about whether or when a source
// is checked. eligible is the caller's geography verdict (normally ServesHome); region its rank.
//
// ⚠ The three-state override is resolved HERE, by FetchEvery, and handed to the fetcher already
// decided (§10 V38c). Re-deriving nil-vs-0-vs-N in the fetcher is how the two would drift, and the
// way they would drift is toward treating "never" as "inherit" — fetching from a source the
// operator opted out of.
func (f FillerSource) FetchPlan(eligible bool, region int, globalEvery time.Duration) acquisition.FetchSource {
	every, pollable := f.FetchEvery(globalEvery)
	if !pollable {
		every = 0
	}
	return acquisition.FetchSource{
		ID: f.ID, Kind: f.Kind, URI: f.URI, Enabled: f.EffectiveEnabled() && eligible, Region: region,
		NeverFetch:        !pollable,
		Every:             every,
		LastCheckedAt:     f.LastCheckedAt,
		CheckFailureCount: f.CheckFailureCount,
		CheckRetryAt:      f.CheckRetryAt,
		CheckLeaseUntil:   f.CheckLeaseUntil,
		MaxPerRun:         f.MaxPerRun(0),
		ScanCheckpoint:    f.ScanCheckpoint,
	}
}

// Fetchable reports whether this source can be DOWNLOADED FROM — i.e. whether it may enter a
// pull plan and be handed to the ingest job.
//
// ⚠ **Not every row in `filler_sources` is fetchable (V37).** Migration 00029 seeds the
// config-backed singletons (`folder`, `library`) into the same table as the operator-registered
// remotes, and those are SCANNED, not fetched — the folder has no URL to download from and its
// `uri` is empty.
//
// Filtering on `Enabled` alone would put a folder row in a pull plan and hand `Ingest` an empty
// string on approval: a fetch of nothing, enqueued as real work. The check lives on the domain
// type rather than being re-derived at each call site because there are two (propose and the
// approve-time re-check) and they must not disagree about what is fetchable.
func (f FillerSource) Fetchable() bool {
	switch f.Kind {
	case "folder", "library":
		return false
	default:
		return f.URI != ""
	}
}

// Scannable reports whether this source is read from local/LAN storage rather than downloaded.
//
// ⚠ **The sibling of Fetchable, and the two are deliberately not opposites of one another.** They
// answer different questions and a row can be neither: a `remote` with an empty URI is unusable
// by both. Folding them into one `!Fetchable()` would make "we cannot download this" mean "so
// scan it", which for a malformed remote row means scanning a path the operator never gave us.
//
// ⚠ V38c returned `library` to this set. V35 had it scanned by nothing at all — the media server
// was out of the filler path — and §10 records why that reversed. `folder` and `library` differ
// in WHERE they read (a filesystem path vs a media-server library) but agree on the important
// part: nothing is downloaded, so neither belongs in a pull plan.
func (f FillerSource) Scannable() bool {
	switch f.Kind {
	case "folder", "library":
		return f.URI != ""
	default:
		return false
	}
}

// Configured reports whether this source has been pointed at anything (§10 V51c).
//
// ⚠ **The third state `Fetchable`/`Scannable` can only answer by side effect.** A row can be
// neither fetchable nor scannable for two entirely different reasons — it is a grouping with
// nothing behind it yet (the seeded `youtube` row, which becomes that provider's empty state), or
// it is a malformed remote — and the Sources tab renders those differently: one is an invitation,
// the other is a fault. Reading "not fetchable and not scannable" as either would be wrong half
// the time.
//
// It replaces three inline `URI == ""` tests that each re-derived the same idea in a different
// file, which is how one of them ends up disagreeing after a kind is added.
func (f FillerSource) Configured() bool { return f.URI != "" }

// NewFillerSource builds a source that is ON.
//
// ⚠ **A constructor rather than a struct literal, because the safe value here is not the zero
// value.** `Enabled` is a bool, so `store.FillerSource{ID: …}` means *disabled* — a source that
// an operator just added and that silently never fetches, with a switch in the UI already
// showing "off" and no explanation. Every add path goes through here so that cannot happen; the
// only way to create a disabled source is to switch one off afterwards, which is what the
// operator would expect to have to do.
func NewFillerSource(id, kind, uri, label string, createdAt time.Time) FillerSource {
	return FillerSource{ID: id, Kind: kind, URI: uri, Label: label, CreatedAt: createdAt, Enabled: true}
}
