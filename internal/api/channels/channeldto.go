package channels

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/api/httpcore"
	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
)

// The channel WIRE SHAPE and the mapping to and from it (§7.1).
//
// Kept apart from channels.go: translation is a different job from handling, and keeping it here
// means a DTO change is reviewable without reading past fifteen handlers.
//
// The direction of the mapping matters. `channelToDTO` is a projection — it summarises the
// desired lineup as counts rather than dumping every slot, because a channel resource is not a
// schedule. `mergeLineupEdit` goes the other way and is deliberately a MERGE rather than a
// replace: an edit carries only what the operator changed, so a naive overwrite would silently
// discard fields the UI never sent.

// ChannelDTO is the API view of a scheduler channel (§9). The desired lineup is
// summarized (counts) rather than dumped slot-by-slot on the channel resource; the
// intent-level lineup rides in `lineup`.
type ChannelDTO struct {
	ID       string `json:"id" example:"ch_abc123"`
	Revision int64  `json:"revision" minimum:"1" doc:"Optimistic-concurrency revision. Send this value with PATCH; a stale edit is rejected instead of overwriting a newer channel definition."`
	Name     string `json:"name" example:"Saturday Morning Cartoons"`
	Number   int    `json:"number" example:"42" doc:"Guide channel number"`
	Group    string `json:"group,omitempty" example:"Kids"`
	Logo     string `json:"logo,omitempty" doc:"Channel icon URL — pushed to Tunarr's channel icon (from TMDB, an upload, or set directly)"`
	// LogoImage is the image record when `logo` points at this instance's image service (§22),
	// and absent when it is an external URL an operator pasted.
	//
	// ⚠ It ENRICHES `logo` rather than replacing it. The frontend's <Image> primitive needs real
	// width/height, the ThumbHash and both srcsets — none of which a URL carries — but an external
	// logo is a supported configuration, not a legacy state, so the plain URL has to keep working.
	LogoImage *httpcore.ImageDTO `json:"logoImage,omitempty" doc:"The image record when the logo is served by this instance's image service; absent for an external URL"`
	Strategy  string             `json:"strategy" enum:"sequential,shuffle,time_slot"`
	Status    string             `json:"status" enum:"building,live,empty,drifted,detached,paused" doc:"Loomarr-side channel status (§9)"`
	// InAppPlayable is the server-resolved surfability truth (§9.1 V57). It includes the
	// global-backend/channel-override precedence and lifecycle state, so Web/native clients never
	// grow their own subtly different copy of those rules.
	InAppPlayable bool   `json:"inAppPlayable" doc:"True when this channel can be tuned by Loomarr's in-app player"`
	TunarrID      string `json:"tunarrId,omitempty" doc:"Server-assigned id of the retained managed Tunarr projection; empty until the first-ever successful Tunarr projection and retained after a later switch to internal playout"`
	IntentRef     string `json:"intentRef,omitempty" doc:"The suggestion job this channel came from, while that job is kept; absent once it is purged and for a hand-made channel"`
	FromRequest   bool   `json:"fromRequest" doc:"True when the channel was made from a member's request, which refine and auto-curate re-run; false for a hand-made channel"`
	// CreatedAtMs and RequestedBy are Home's "New channel" card (#1663): "added Tuesday",
	// "requested by …". Both absent when unknown (a hand-made channel has no requester).
	CreatedAtMs int64  `json:"createdAtMs,omitempty" doc:"When the channel was created (Unix ms); absent for an older channel no approval dates"`
	RequestedBy string `json:"requestedBy,omitempty" doc:"Name of the person whose request made this channel; absent for a hand-made channel"`
	// Decade is the decade the channel's era sits in, the same value that picks its on-screen logo's
	// palette (#2767). Colour is the client's business; the server says only which decade.
	Decade       int `json:"decade,omitempty" example:"1980" doc:"The decade the channel's era sits in (1980 for the 1980s); absent when the channel has no single-decade era"`
	ProgramCount int `json:"programCount" doc:"Real playable programs (available titles) in the desired lineup"`
	PendingCount int `json:"pendingCount" doc:"Lineup titles not yet available — awaiting acquisition (coming-soon gaps + pod-fill placeholders). Health keys on this: pendingCount==0 means every title is ready, even on a channel full of commercial breaks."`
	BreakCount   int `json:"breakCount" doc:"Commercial-break gaps (§10) — NOT titles; a healthy break-heavy channel has a large breakCount and zero pendingCount"`
	SlotCount    int `json:"slotCount" doc:"Total desired slots incl. breaks + placeholders. NOT a readiness signal — use programCount/pendingCount (a break gap inflates this without any title pending). Kept for diagnostics."`
	// NothingToPlay is why the channel has no programme at all (#3357), one reason for the screens
	// that show it off air. Findings lists each title's own.
	NothingToPlay *schedule.NothingToPlay `json:"nothingToPlay,omitempty" doc:"Why the channel has no programme at all; absent when it has one, and on a paused, detached or building channel"`
	// Policy is the channel's ChannelPolicy (programming-design §2): what an operator or a
	// proposal decided about scope/audience/separation/ordering/seasonal and the rest — the UI
	// renders these as policy chips. Empty ⇒ the channel runs on built-in defaults.
	Policy schedule.ChannelPolicy `json:"policy" doc:"Programming policy (scope/audience/separation/ordering/seasonal and the rest): what an operator or a proposal decided"`
	// Findings is what the last reconcile found (programming-design §2.1): the relaxation-ladder
	// steps it applied and the lineup titles that cannot air, which the UI renders as relaxation
	// banners and the Info page's cannot-air list. Read-only: no request writes it.
	Findings schedule.ReconcileFindings `json:"findings" doc:"What the last reconcile found: the relaxations it applied and the lineup titles that cannot air. Read-only; each reconcile recomputes it."`
	// Lineup is the intent-level "what should play" — the titles the channel is built
	// from, in order (distinct from the summarized Desired slots above). Read-only here;
	// the diff a refine shows (kept/added/removed) is computed against this. Edits arrive as a
	// whole-list replace on PATCH.
	Lineup []LineupEntryDTO `json:"lineup" doc:"The channel's titles, in order (the intent-level lineup, not the expanded slots)"`
}

// LineupEntryDTO is one title on the channel — enough to display and to diff a refine
// against (a real key + human name/year). Not the full scheduler entry.
type LineupEntryDTO struct {
	Key  string `json:"key" doc:"Provisioning key, e.g. movie:tmdb:603"`
	Name string `json:"name"`
	Year int    `json:"year,omitempty"`
	// State is the entry's acquisition/availability, resolved from the provision Record per
	// key so the "not here yet" badge survives a reload (§7). Only the single-channel GET
	// populates it (the list omits it to avoid an N-query fan-out); "" ⇒ not resolved.
	State  string   `json:"state,omitempty" enum:"available,acquiring,pending,unavailable" doc:"available = in the library, plays now; acquiring = wanted/requested/downloading; pending = added but nothing has requested it yet; unavailable = acquisition gave up."`
	Genres []string `json:"genres,omitempty" maxItems:"16"` // TMDB gives a title a handful; 16 is far past that
	// SeasonMin/SeasonMax surface a series entry's airing season window (§8/§9) so the
	// UI can show and edit "seasons 1–10". 0 = unbounded on that end (all seasons).
	SeasonMin int `json:"seasonMin,omitempty" doc:"series airing window: first season (0 = unbounded)"`
	SeasonMax int `json:"seasonMax,omitempty" doc:"series airing window: last season (0 = unbounded)"`
	// Acquisition progress (§18.1), surfaced on an `acquiring` entry so the UI can show how
	// far along a download is. Progress is a 0..1 fraction from the direct-arr queue poll; on
	// the Seerr path it stays 0 and the meaning rides DownloadStatus ("Downloading" / "Partly
	// available"), which the UI renders as an indeterminate indicator. Empty/zero once
	// available or on a pending entry with no record yet.
	Progress       float64 `json:"progress,omitempty" doc:"Download completion 0..1 (arr queue poll); 0 = indeterminate on the Seerr path"`
	ETAText        string  `json:"etaText,omitempty" doc:"Human time-left from the download client (direct arr only)"`
	DownloadStatus string  `json:"downloadStatus,omitempty" doc:"Coarse acquisition status label (e.g. Downloading, Partly available) or the arr download-client status"`
}

// lineupEntryState collapses the provision.Record lifecycle (plus the no-record case) into
// the small UI-facing vocabulary the lineup badge needs. A key with NO record is `pending`,
// not `unavailable`: a manually-added title has a lineup entry but no Record until the
// acquisition pipeline creates one, and "gave up" (unavailable) is a different thing from
// "nobody has asked for it yet".
func lineupEntryState(rec provision.Record, found bool) string {
	if !found {
		return "pending" // added to the lineup, but no acquisition Record exists yet
	}
	switch rec.State {
	case provision.Available:
		return "available"
	case provision.Wanted, provision.Requested, provision.Downloading:
		return "acquiring"
	case provision.Unavailable:
		return "unavailable"
	default:
		return "pending"
	}
}

// entryAcq is what the per-entry resolver returns: the collapsed lineup state plus the
// acquisition progress fields (§18.1) for an in-flight entry, so a single GetTitle populates
// both the badge and the progress indicator.
type entryAcq struct {
	State          string
	Progress       float64
	ETAText        string
	DownloadStatus string
}

// channelToDTO renders a channel for the API. entryState, when non-nil, resolves each
// lineup entry's acquisition state + progress by key (the single-channel handlers pass a
// store-backed resolver; the list passes nil to skip the per-entry lookups it does not need).
// logoImage, when non-nil, resolves the channel's logo URL to an image record — pre-resolved by
// the caller precisely so the list handler does not turn into an N+1 (see logoImageResolver).
func channelToDTO(ch channelstore.Channel, entryState func(provision.Key) entryAcq, logoImage func(string) *httpcore.ImageDTO) ChannelDTO {
	d := schedule.DesiredLineup{Slots: ch.Desired}
	lineup := make([]LineupEntryDTO, 0, len(ch.Lineup))
	for _, e := range ch.Lineup {
		dto := LineupEntryDTO{
			Key: string(e.Key), Name: e.Title, Year: e.Year, Genres: e.Genres,
			SeasonMin: e.SeasonMin, SeasonMax: e.SeasonMax,
		}
		if entryState != nil {
			acq := entryState(e.Key)
			dto.State = acq.State
			dto.Progress, dto.ETAText, dto.DownloadStatus = acq.Progress, acq.ETAText, acq.DownloadStatus
		}
		lineup = append(lineup, dto)
	}
	out := ChannelDTO{
		ID: ch.ID, Revision: ch.Revision, Name: ch.Name, Number: ch.Number, Group: ch.Group, Logo: ch.Logo,
		Strategy: string(ch.Strategy), Status: string(ch.Status),
		TunarrID: ch.TunarrID, IntentRef: ch.IntentRef, FromRequest: ch.FromRequest,
		Decade:       schedule.WatermarkEraDecade(ch.Policy.Scope),
		ProgramCount: d.ProgramCount(), PendingCount: d.PendingCount(),
		BreakCount: d.BreakCount(), SlotCount: len(ch.Desired),
		NothingToPlay: schedule.WhyNothingToPlay(ch.Status, ch.Desired, ch.Findings),
		Policy:        ch.Policy.WithAutomaticUnrated(), Findings: ch.Findings, Lineup: lineup,
	}
	if logoImage != nil && ch.Logo != "" {
		out.LogoImage = logoImage(ch.Logo)
	}
	if !ch.CreatedAt.IsZero() {
		out.CreatedAtMs = ch.CreatedAt.UnixMilli()
	}
	return out
}

// channelDTOAt is every handler's channel rendering. requesters comes from channelRequesters, so
// each response that carries a channel names its requester the same way.
func (s *Handlers) channelDTOAt(ch channelstore.Channel, entryState func(provision.Key) entryAcq, logoImage func(string) *httpcore.ImageDTO, requesters map[string]string, checkpoint httpcore.BackendCheckpoint) ChannelDTO {
	out := channelToDTO(ch, entryState, logoImage)
	out.InAppPlayable = httpcore.InAppPlayableAt(ch, checkpoint)
	out.RequestedBy = requesters[ch.ID]
	return out
}

// channelRequesters is one read naming every channel's requester. It only decorates the response,
// so a failure leaves requestedBy out rather than failing the request.
func (s *Handlers) channelRequesters(ctx context.Context) map[string]string {
	requesters, err := s.store.ChannelRequesters(ctx)
	if err != nil {
		s.log.Warn("channel requesters unavailable", "err", err)
	}
	return requesters
}

// (inAppPlayableAt lives in httpcore as InAppPlayableAt, shared with the playout routes.)

// entryStateResolver returns a per-key acquisition-state lookup for a SINGLE channel's DTO
// (getChannel/createChannel/updateChannel/reconcileChannel). A channel has at most a few
// dozen lineup entries, so a GetTitle per key is cheap here — and this path is per-request,
// not a list fan-out. A key with no Record resolves to `pending` (lineupEntryState), so a
// manually-added, not-yet-requested title reads as pending durably rather than only at
// add-time. The list endpoint deliberately does NOT use this (it shows counts, not entries).
func (s *Handlers) entryStateResolver(ctx context.Context) func(provision.Key) entryAcq {
	return func(key provision.Key) entryAcq {
		rec, err := s.store.GetTitle(ctx, key)
		found := err == nil
		acq := entryAcq{State: lineupEntryState(rec, found)}
		// Surface progress only for an in-flight entry (acquiring). An available/pending/
		// unavailable entry has no meaningful live progress, and the record's stale
		// download fields (e.g. a lingering label after success) must not leak onto it.
		if found && acq.State == "acquiring" {
			acq.Progress, acq.ETAText, acq.DownloadStatus = rec.Progress, rec.ETAText, rec.DownloadStatus
		}
		return acq
	}
}

// mergeLineupEdit turns a whole-list lineup edit (the DTO shape the read side emits) into
// scheduler entries, for the PATCH path (§7). The read DTO is deliberately lossy — it
// drops a series' season range, the content rating, and the runtime cap — so a naive
// DTO→entry rebuild would silently reset those on an unrelated reorder. The fix: for each
// incoming entry, if its key already exists in the current lineup, carry that entry's rich
// metadata forward and only take the (possibly edited) name/year/genres from the DTO; a
// genuinely new key becomes a fresh entry (its rating/duration heal from the library at
// reconcile). Order follows the incoming list (add/remove/reorder in one payload). Every
// key is validated up front — a malformed key fails the whole edit rather than landing a
// junk entry. A key not `available` in the library is fine: it renders as a pending slot
// until the title lands (§9), so this never plays or acquires unapproved content.
func mergeLineupEdit(current []schedule.LineupEntry, edit []LineupEntryDTO) ([]schedule.LineupEntry, error) {
	incoming, err := LineupEntriesFromDTOs(edit)
	if err != nil {
		return nil, err
	}
	return schedule.ApplyLineup(current, incoming, schedule.LineupReplace,
		schedule.ApplyOpts{PreserveByKey: true, Now: time.Now().UTC()}), nil
}

// LineupEntriesFromDTOs validates + converts the lossy edit DTOs into partial LineupEntries
// (display fields + an optional season window; rich scheduling metadata is carried forward
// from the current entry by ApplyLineup's PreserveByKey, §7). Shared by the PATCH merge and
// the programming/preview draft so a preview lowers the edit exactly as the save would.
func LineupEntriesFromDTOs(edit []LineupEntryDTO) ([]schedule.LineupEntry, error) {
	// The schema's maxItems says the same (struct tags cannot spell the constant; a test holds
	// them together), so this is the check for a caller that did not come through the schema.
	if len(edit) > schedule.MaxLineupEntries {
		return nil, fmt.Errorf("lineup has %d entries, but a channel's lineup holds at most %d",
			len(edit), schedule.MaxLineupEntries)
	}
	incoming := make([]schedule.LineupEntry, 0, len(edit))
	seen := make(map[provision.Key]struct{}, len(edit))
	for i, dto := range edit {
		key := provision.Key(strings.TrimSpace(dto.Key))
		if _, _, _, ok := provision.ParseKey(key); !ok {
			return nil, fmt.Errorf("entry %d: malformed key %q", i, dto.Key)
		}
		if _, dup := seen[key]; dup {
			return nil, fmt.Errorf("entry %d: duplicate key %q in lineup", i, dto.Key)
		}
		seen[key] = struct{}{}
		incoming = append(incoming, schedule.LineupEntry{
			Key: key, Title: dto.Name, Year: dto.Year, Genres: dto.Genres,
			SeasonMin: dto.SeasonMin, SeasonMax: dto.SeasonMax,
		})
	}
	return incoming, nil
}
