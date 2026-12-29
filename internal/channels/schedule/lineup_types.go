package schedule

import (
	"fmt"
	"time"

	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/platform/rating"
)

// DesiredLineup is the ordered set of Slots a channel *should* have right now,
// computed from its approved lineup + current availability (§9). It is the
// "desired" half of desired-vs-actual reconciliation: the reconcile engine diffs
// it against Tunarr's actual channel state and applies the minimal calls.
type DesiredLineup struct {
	ChannelID string
	Slots     []Slot
	// Trace is the bounded scheduler-owned evidence for this exact computation (§8.4).
	Trace ScheduleTrace
	// Excluded reports what the audience/scope hard filters dropped (§4), surfaced
	// at reconcile + proposal so a metadata gap is visible. Empty when nothing was
	// filtered (or no policy is set).
	Excluded ExclusionReport
	// Unairable lists the lineup titles that put nothing into the cycle, with why (#4140), in
	// lineup order. Reconcile records it in the channel's findings for the channel page.
	Unairable []UnairableTitle
	// Resting counts the titles the active rule or the seasonal bench rests for now, so a channel
	// with nothing on says its titles come back rather than blaming its limits (#3357).
	Resting int
	// Applied records the relaxation-ladder steps taken this computation (§7), recorded
	// in the channel's findings by the reconcile engine and surfaced in the UI. Empty
	// when the eligible pool satisfied the policy with no relaxation.
	Applied []AppliedRelaxation
	// EligibleKeys is the set of program keys the library can currently supply for this
	// channel — the resolved programs BEFORE the rolling-window truncation and any rule
	// narrowing removed some from the aired slice (§6.5). Drift detection compares
	// against THIS, not Slots: a key that left Slots but is still eligible was rotated
	// out by the window/rule (normal, not drift); a key gone from Eligible truly vanished
	// from the library (real drift → StatusDrifted).
	EligibleKeys map[provision.Key]bool
	// HolidayEpisodes summarises the auto-mode holiday-episode feature per selected holiday,
	// open or soonest first (§6 "Holiday episodes"). Nil outside auto mode.
	HolidayEpisodes []HolidayEpisodes
	// Cycle sizes the whole ordered deck — before the rolling-window slice — so the UI can say
	// what one pass through this channel means ("226 episodes, about 3½ days") from the same
	// computation that ships the guide.
	Cycle CycleSummary
}

// CycleSummary is the size of one full pass through a channel's playable deck: every program
// the active rule and seasonal bench leave in, counted once however the rolling window slices it.
// Pending (not yet available) titles are not counted — they cannot air.
type CycleSummary struct {
	Episodes int
	Movies   int
	Series   int // distinct shows the episodes belong to
	// RuntimeMs is the programme runtime of the deck, without commercial breaks.
	RuntimeMs int64
}

func summarizeCycle(deck []Slot) CycleSummary {
	var c CycleSummary
	// Shows are told apart by the series identity key, not the title: two shows can share a name
	// (a remake) and are still two shows on the channel.
	shows := map[provision.Key]bool{}
	// The deck is pre-split: Segment is only stamped later, by interleaveBreaks, so every program
	// here is a whole airing. A multi-part story is one slot per part, each counted as an episode.
	for _, s := range deck {
		if !s.IsProgram() {
			continue
		}
		c.RuntimeMs += s.DurationMs
		if s.SeriesTitle != "" || s.Season > 0 || s.Episode > 0 {
			c.Episodes++
			shows[s.Key] = true
		} else {
			c.Movies++
		}
	}
	c.Series = len(shows)
	return c
}

// ProgramCount returns how many slots are real playable programs (§9: a channel
// with zero programs must still be live via filler/flex — never dead air). A programme split at
// natural breaks counts once: its later segments are the same airing.
func (d DesiredLineup) ProgramCount() int {
	n := 0
	for _, s := range d.Slots {
		if s.IsProgram() && s.Segment <= 1 {
			n++
		}
	}
	return n
}

// PendingCount returns how many slots hold a lineup title that is NOT yet
// available — an explicit "coming soon" gap (SlotPending) or a pod-fill
// placeholder (a SlotFiller that still carries the entry's Key, pending.go).
// These are the slots genuinely "waiting on acquisition". A commercial-break
// gap (keyless SlotFiller, §10 interleaveBreaks) is deliberately NOT one — that
// distinction is the whole point: a fully-acquired channel with ad breaks has
// PendingCount 0 and must read healthy, not "still filling in".
func (d DesiredLineup) PendingCount() int {
	n := 0
	for _, s := range d.Slots {
		if s.Kind == SlotPending || (s.Kind == SlotFiller && s.Key != "") {
			n++
		}
	}
	return n
}

// BreakCount returns how many slots are commercial-break gaps — keyless
// SlotFiller inserted between programs by interleaveBreaks (§10). A pod-fill
// placeholder (SlotFiller WITH a Key) is a pending title, not a break, so the
// Key check keeps the two apart.
func (d DesiredLineup) BreakCount() int {
	n := 0
	for _, s := range d.Slots {
		if s.Kind == SlotFiller && s.Key == "" {
			n++
		}
	}
	return n
}

// Availability answers, for a provisioning Key, whether the title is available
// and (if so) its library item id. The reconcile engine backs this with the
// store/library; pure tests back it with a map. Mirrors §9's "compute desired
// from the approved lineup + live availability".
type Availability interface {
	// Resolve returns (libraryItemID, durationMs, true) if key is available now,
	// else ("", 0, false). durationMs is the program runtime from the library (§9,
	// §10 RunTimeTicks) — a program slot needs it (Tunarr rejects duration ≤ 0).
	// It must be side-effect free from the caller's view.
	//
	// For a SERIES key, Resolve returns available=false: a show isn't directly
	// playable (no single item/runtime). Series resolve via ResolveEpisodes.
	Resolve(key provision.Key) (libraryItemID string, durationMs int64, available bool)

	// ResolveEpisodes expands a SERIES key into its episode programs, in
	// season/episode order (§9 series expansion). A result with no programs is
	// unavailable (→ pending slot). Each episode carries its own library item id
	// + duration. Side-effect free.
	ResolveEpisodes(key provision.Key) EpisodeResolution
}

// EpisodeResolution is the complete answer at the series-resolution seam. It
// keeps cache-refresh detail behind Availability while making the one fact the
// scheduler needs explicit: whether editorial evidence is current enough to
// narrow an otherwise safe playable deck. The zero value permits editorial
// selection so ordinary adapters need not learn cache policy.
type EpisodeResolution struct {
	Programs             []ResolvedProgram
	EditorialUnavailable bool
}

// ResolvedProgram is one concrete playable program (a movie or a single episode)
// with the fields a program Slot needs. Used by series expansion (§9). Season is
// the episode's season number (0 for a movie / unknown), used to apply a lineup
// entry's optional season range.
type ResolvedProgram struct {
	LibraryItemID string
	// Title is evidence as well as a name: holiday matching and multi-part detection read it. What
	// a viewer reads is shownTitle.
	Title string
	// TitleFromFile is a Title the Library took from the episode's file, so no viewer is shown it
	// (#4509).
	TitleFromFile bool
	DurationMs    int64
	Season        int
	// Year is this episode's production year (0 = unknown), used to enforce a
	// series Channel's era scope at the playable-program boundary.
	Year int
	// Episode / EpisodeEnd are the episode number and (for a single-file multi-part
	// item) its last spanned number — the media server's IndexNumber/IndexNumberEnd.
	// Feed multi-part detection (§5): 0 = unknown/movie. EpisodeEnd 0 = single episode.
	Episode    int
	EpisodeEnd int
	// PartGroup / PartIndex are assigned by assignPartGroups (§5 multi-part): all parts of
	// one two-parter share a PartGroup, PartIndex is their 1-based play order. "" = standalone.
	// resolveEntry copies these onto the program Slot so the deck keeps a group atomic.
	PartGroup string
	PartIndex int
	// OfficialRating is THIS episode's own rating, checked against the ceiling at expansion
	// (§4). "" = the media server has none for the episode, which INHERITS the parent series'
	// rating rather than failing closed — see episodeVerdict for why.
	OfficialRating rating.Rating
	// CommunityRating, Overview, and Tags are editorial evidence supplied by the
	// media server. They never override scope or audience safety; an optional
	// EpisodeSelection consumes them only after those hard filters have passed.
	CommunityRating float64
	Overview        string
	Tags            []string
	// AirDate is the episode's original air date (zero = unknown), holiday evidence only (§6).
	// Persisted like OfficialRating: cached rows written before it existed decode as zero —
	// "no date", which judges exactly as before — until the refresh sweep repopulates them.
	AirDate time.Time `json:",omitzero"`
}

// shownTitle is the name the guide, a channel's timeline and XMLTV show for the episode, beside its
// series' name. One the Library only knows by its file is "Episode 5", as a catalogue calls an
// episode it has no title for.
func (p ResolvedProgram) shownTitle() string {
	if p.TitleFromFile && p.Episode > 0 {
		return fmt.Sprintf("Episode %d", p.Episode)
	}
	return p.Title
}

// PendingPolicy is what to place where a lineup entry's title is not yet
// available (§9 pending-slot policy). Default is pod-fill.
type PendingPolicy string

const (
	// PodFill: fill the gap with matched filler so the timeline is continuous
	// (§9 default — "never dead air").
	PodFill PendingPolicy = "pod_fill"
	// ComingSoon: leave an explicit pending slot (a "coming soon" interstitial
	// card is a config alternative, §9). The slot stays SlotPending.
	ComingSoon PendingPolicy = "coming_soon"
)

// LineupEntry is one item of a channel's *approved* lineup (from a proposal,
// §8): the intent-level "this should play here". Availability decides whether it
// becomes a program slot or a pending slot this reconcile.
type LineupEntry struct {
	Key        provision.Key // provisioning key of the intended title
	Title      string        // display label
	DurationMs int64         // known runtime, if any (0 = unknown)
	// SeasonMin/SeasonMax optionally constrain a SERIES entry to a season range
	// (inclusive; 0 = unbounded on that end) — an intent-level filter such as
	// "old-school Simpsons" (§9 series expansion). Ignored for movies.
	SeasonMin int
	SeasonMax int
	// EpisodeSelection is an approved, per-series editorial selector applied
	// after hard episode filters and before ordering. Empty preserves the full run.
	EpisodeSelection EpisodeSelection `json:"episodeSelection,omitempty"`
	// Policy-enforcement metadata, stamped from the grounded ProposalItem at
	// channel-create time (programming-design §4): the audience filter, era/genre
	// scope, and runtime cap read these off the entry so enforcement stays a pure
	// entry-set filter with no per-reconcile library I/O. For a series these are the
	// SERIES' values (v1 series-level ceiling; episodes carry no per-episode rating).
	OfficialRating rating.Rating // media-server content rating, normalized at enforcement
	Genres         []string      // for genre scope + corroborating a seasonal mood word (§6)
	Year           int           // for era scope + seasonal windowing
	RuntimeSec     int           // for the runtimeMax cap; 0 = unknown (not filtered on runtime)
	// CollectionID is the TMDB collection (franchise) a MOVIE belongs to (§5 franchise
	// ordering): films sharing a CollectionID > 0 are kept together, in release-year order,
	// as an atomic block. Tri-state so the reconcile heal is a ONE-TIME repair, not a
	// per-sweep TMDB call: 0 = not resolved yet (heal it); >0 = a real collection id;
	// -1 = resolved, standalone (no collection) — a settled answer, never re-fetched.
	// assignFranchiseGroups groups only CollectionID > 0. Healed at reconcile like
	// OfficialRating, so the scheduler reads it with no I/O.
	CollectionID int
	// BoxSetIDs are the household collections (library_collections ids) this title is in,
	// backing scope.collections (programming-design §2.2). A copy, re-stamped by every
	// reconcile from the collections themselves, so enforcement stays a pure entry-set filter
	// and the schedulers that read a stored lineup (preview, playout timeline) need no library
	// I/O. Only ids a channel's scope names are ever compared, and those are kept by the
	// collections they name, so a stale id here never matches anything.
	//
	// ⚠ Distinct from CollectionID one field up, which is the TMDB FRANCHISE id. Same English
	// word, different namespaces: a franchise is an integer from TMDB, a household collection
	// is an opaque id naming a shelf someone made. Never compare the two.
	BoxSetIDs []string
	// BoxSetsResolved records that a lookup has ANSWERED for this entry, which nil/empty
	// BoxSetIDs cannot: "not looked up yet" and "in no collection" are both empty, and
	// nil-vs-empty does not survive a JSON round trip. An unanswered entry passes a collection
	// scope (boxSetOK fails open), so a channel is never emptied before the first lookup.
	BoxSetsResolved bool
	// Networks are a SERIES' broadcast networks from the Library, the one it premiered on first; a
	// movie has none. Stamped by the reconcile heal, like BoxSetIDs, so the channel's network
	// (DeriveFiller) is read with no library I/O. Internal: never on the wire.
	Networks []string `json:"networks,omitempty"`
	// Fit is how well this title serves the channel's intent, in (0, 1]: the confidence of the
	// suggest or re-curation pick that added or last re-scored it. 0 means unscored (a manual
	// add, or an entry that predates scoring) and reads as neutral (UnscoredFit) wherever a
	// score is needed. A real confidence is floored at MinFit when stamped, so 0 stays
	// unambiguous. Internal: never on the wire.
	Fit float64 `json:"fit,omitempty"`
	// AddedAt is when the binder first put this title on the lineup. Zero means unknown (a
	// manual add, or an entry that predates the field). It bounds how long a never-aired
	// title has been waiting. Internal: never on the wire.
	AddedAt time.Time `json:"addedAt,omitzero"`
	// Grown names the growth batch that added this title by itself (#4333), so a batch can be undone
	// as one; empty means a seed, which the channel's own picks are and which draw its line.
	Grown string `json:"grown,omitempty"`
}

// MinFit is the smallest Fit a scored entry stores; a pick scored at (or rounded to) zero
// still counts as scored, because Fit == 0 is reserved for "unscored".
const MinFit = 0.01

// UnscoredFit is the neutral fit an unscored entry is read as: halfway, so a manual add is
// neither favoured nor first to go.
const UnscoredFit = 0.5

// EffectiveFit is the entry's fit with the unscored case resolved to UnscoredFit.
func (e LineupEntry) EffectiveFit() float64 {
	if e.Fit <= 0 {
		return UnscoredFit
	}
	return e.Fit
}

// StampFit converts a pick's model confidence into a stored Fit: 0 (no confidence given)
// stays unscored, anything else is clamped to [MinFit, 1].
func StampFit(confidence float64) float64 {
	if confidence <= 0 {
		return 0
	}
	return min(max(confidence, MinFit), 1)
}

// inSeasonRange reports whether an episode season falls within the entry's
// optional [SeasonMin, SeasonMax] (0 = unbounded on that end).
func (e LineupEntry) inSeasonRange(season int) bool {
	if e.SeasonMin > 0 && season < e.SeasonMin {
		return false
	}
	if e.SeasonMax > 0 && season > e.SeasonMax {
		return false
	}
	return true
}
