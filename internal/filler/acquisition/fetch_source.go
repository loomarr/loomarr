package acquisition

import (
	"errors"
	"time"

	"github.com/loomarr/loomarr/internal/filler/source"
)

// FetchLimits bounds one auto-fetch pass. All are read per run (hot-apply), never captured.
type FetchLimits struct {
	// MaxPerRun caps items ONE source may pull per poll. ⚠ The bound that stops "add a source"
	// meaning "download a collection of thousands tonight".
	MaxPerRun func() int
	// MaxProviderPerRun caps the combined work of all Sources for one provider in one fetch
	// pass. It is an internal protection rather than another operator-facing setting.
	MaxProviderPerRun func() int
	// MaxCatalogClips stops auto-fetch once the catalog reaches this size, until clips no channel needs
	// have made way (WaitingForPlaces).
	//
	// ⚠ Bounds the UNATTENDED path only. An admin queueing a clip or approving a pull is a
	// deliberate act that this must not block: a ceiling on what happens while nobody is looking
	// is not a ceiling on what someone chooses to do.
	MaxCatalogClips func() int
	// MinDuration and MaxDuration are the existing filler envelope. They apply to automatic
	// selection from a provider whose listing can supply an honest known duration before download,
	// such as YouTube's flat listing.
	MinDuration func() time.Duration
	MaxDuration func() time.Duration
	// Compilations holds compilation reels back from every scheduled source until automatic
	// splitting is certified (#1773). The zero gate takes them.
	Compilations CompilationGate
}

// FetchSource is one pollable source.
type FetchSource struct {
	ID string
	// Kind is the ID of the source's provider (source.ID). A source whose provider is not
	// registered is inert: a pass skips it and leaves the row alone.
	Kind    string
	URI     string
	Enabled bool
	// Region is the source's country in the installation's preference order (#2035): 0 for home,
	// then each fallback country. A pass asks home sources first.
	Region int
	// NeverFetch is the resolved automatic-download opt-out. It stays separate from Every so
	// zero-value test and embedding sources remain immediately due without confusing that with
	// the store's explicit `fetch_every_seconds = 0` state.
	NeverFetch bool
	// Every is the resolved automatic-download interval. The store owns the
	// nil/0/N resolution so the planner cannot confuse inheritance with opting out. A zero value
	// here means no due delay; NeverFetch is the explicit off fact.
	Every time.Duration
	// LastCheckedAt is the last successful bounded check, whether or not it found a new item.
	LastCheckedAt time.Time
	// CheckFailureCount/CheckRetryAt retain provider backoff across restarts. CheckLeaseUntil
	// prevents a scheduled pass and Look for new clips from listing the same source together.
	CheckFailureCount int
	CheckRetryAt      time.Time
	CheckLeaseUntil   time.Time
	// MaxPerRun is this source's resolved per-run cap — its override, or the global default.
	// Zero means "use the global", which the caller has already applied.
	MaxPerRun int
	// ScanCheckpoint is durable progress through the provider's bounded listing. A provider that
	// does not resume leaves it empty.
	ScanCheckpoint source.Checkpoint
}

// SourceCheckCompletion is committed atomically with lease release. ReplaceOutcomes begins a new
// sweep; otherwise Outcomes extend the summary retained by an in-progress cursor.
type SourceCheckCompletion struct {
	CheckedAt  time.Time
	Checkpoint source.Checkpoint
	// Waiting are the items the check read and left. The checkpoint is past them, so they are
	// remembered with it. Settled are the ids that wait no longer: those it queued, and those
	// acquired by another route.
	Waiting         []source.Item
	Settled         []string
	Outcomes        source.Outcomes
	ReplaceOutcomes bool
}

const SourceCheckLease = 30 * time.Minute

var (
	ErrSourceCheckInProgress = errors.New("filler: source check already in progress")
	ErrSourceCheckClaimLost  = errors.New("filler: source check claim lost")
	ErrFetchSourceNotFound   = errors.New("filler: source not found")
)

// NextAutomaticCheck returns the earliest time this source may be checked. Disabled, opted-out,
// and local sources have no automatic check to promise.
func (s FetchSource) NextAutomaticCheck(now time.Time) (time.Time, bool) {
	if !s.Enabled || s.NeverFetch || s.URI == "" || s.Kind == "folder" || s.Kind == "library" {
		return time.Time{}, false
	}
	due := now
	if !s.LastCheckedAt.IsZero() {
		due = s.LastCheckedAt.Add(s.Every)
	}
	if s.CheckRetryAt.After(due) {
		due = s.CheckRetryAt
	}
	if s.CheckLeaseUntil.After(due) {
		due = s.CheckLeaseUntil
	}
	if due.Before(now) {
		due = now
	}
	return due, true
}

// SourceCheckRetryDelay is the bounded provider-listing retry ladder. Attempts after the third
// remain hourly until a successful check clears the durable failure count.
func SourceCheckRetryDelay(failures int) time.Duration {
	switch {
	case failures <= 1:
		return time.Minute
	case failures == 2:
		return 5 * time.Minute
	case failures == 3:
		return 15 * time.Minute
	default:
		return time.Hour
	}
}
