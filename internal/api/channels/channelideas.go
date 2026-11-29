package channels

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/loomarr/loomarr/internal/api/httpcore"
	"github.com/loomarr/loomarr/internal/channels/ideas"
	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/platform/store/identitystore"
	"github.com/loomarr/loomarr/internal/proposals"
)

// Home's Channel ideas (#1665): channels the household's own library could make, built without
// the LLM because it can be off. Members-only on Home (maintainer H4); the route is RoleMember like
// every Home read, so an admin can call it too. Each idea's reason is typed with its numbers and
// clients word it. Hides are per person.

// IdeaLibrary lists the media library's movies and series for idea building. The composition root
// adapts the library client and caches the listing, because Home reads ideas on every visit.
// member lists only the titles a household member reads (librarystore.MemberTitles): no title
// waiting in Needs you and none ignored. A route passes the caller's role; the demo's stand-in
// for the suggester reads every title.
type IdeaLibrary interface {
	IdeaItems(ctx context.Context, member bool) ([]ideas.Item, error)
}

// ideaHolidayHorizon is how far ahead a holiday becomes an idea: long enough to request and build
// a channel before the window opens.
const ideaHolidayHorizon = 6 * 7 * 24 * time.Hour

func (s *Handlers) registerChannelIdeas(api huma.API) {
	huma.Register(api, httpcore.WithRole(huma.Operation{
		OperationID: "list-channel-ideas", Method: http.MethodGet, Path: "/v1/discovery/ideas",
		Summary: "Channel ideas from your library",
		Description: "Channels the library could make, for Home's Channel ideas (#1665). Built from the library's genres and " +
			"decades that no channel plays yet, and from holidays on now or within six weeks (titles about the holiday, " +
			"matched the way seasonal scheduling matches them). No LLM is involved. Holidays come first, soonest first, " +
			"then the ideas that would put the most titles on air. The caller's hidden ideas are left out. Clients page " +
			"through the list for \"Different ideas\".",
		Tags: []string{"discovery"},
	}, httpcore.RoleMember), s.listChannelIdeas)
	huma.Register(api, httpcore.WithRole(huma.Operation{
		OperationID: "request-channel-idea", Method: http.MethodPost, Path: "/v1/discovery/ideas/{ideaId}/request",
		Summary: "Request a channel from an idea",
		Description: "Puts the idea in the approval queue as the caller's own channel request (#1720): the idea's name, " +
			"its pitch and its library titles become the proposal an admin approves. No LLM is involved, so it works with " +
			"the AI off. Members only (maintainer H4); an admin makes channels directly. While the caller's request for " +
			"this idea waits for approval, asking again returns that request rather than a second one.",
		DefaultStatus: http.StatusAccepted,
		Tags:          []string{"discovery"},
	}, httpcore.RoleMember), s.requestChannelIdea)
	huma.Register(api, httpcore.WithRole(huma.Operation{
		OperationID: "submit-manual-channel", Method: http.MethodPost, Path: "/v1/discovery/manual-channel",
		Summary: "Submit a hand-built channel",
		Description: "Puts a hand-picked lineup through the same gate every other proposal uses (#1817, decision G2): " +
			"an admin's own channel is created (or, with auto-approve, created immediately); a member's goes to the " +
			"approval queue. No LLM is involved, so it works with the AI off. Each picked title is re-checked against " +
			"the library the same way an approver's own additions are — a client can't claim a title is already owned.",
		DefaultStatus: http.StatusAccepted,
		Tags:          []string{"discovery"},
	}, httpcore.RoleMember), s.submitManualChannel)
	huma.Register(api, httpcore.WithRole(huma.Operation{
		OperationID: "hide-channel-idea", Method: http.MethodPut, Path: "/v1/me/hidden-ideas/{ideaId}",
		Summary:     "Hide a channel idea",
		Description: "Hides the idea for the caller only. Idempotent. DELETE is the undo.",
		Tags:        []string{"discovery"},
	}, httpcore.RoleMember), s.hideChannelIdea)
	huma.Register(api, httpcore.WithRole(huma.Operation{
		OperationID: "unhide-channel-idea", Method: http.MethodDelete, Path: "/v1/me/hidden-ideas/{ideaId}",
		Summary:     "Undo hiding a channel idea",
		Description: "Brings a hidden idea back for the caller; unhiding one that isn't hidden is not an error.",
		Tags:        []string{"discovery"},
	}, httpcore.RoleMember), s.unhideChannelIdea)
}

type channelIdeaReasonDTO struct {
	Kind         string `json:"kind" enum:"unaired,holiday" doc:"unaired: count library titles in this facet play on no channel. holiday: a holiday window is on or ahead and count titles are about it."`
	Count        int    `json:"count"`
	HolidayID    string `json:"holidayId,omitempty" doc:"holiday only"`
	HolidayLabel string `json:"holidayLabel,omitempty" doc:"holiday only; the display name the seasonal presets use"`
	StartsAtMs   int64  `json:"startsAtMs,omitempty" doc:"holiday only: the window's start (Unix ms)"`
	EndsAtMs     int64  `json:"endsAtMs,omitempty" doc:"holiday only: the window's end (Unix ms)"`
}

type channelIdeaDTO struct {
	ID    string `json:"id" example:"genre:comedy" doc:"Stable across calls; the handle for hide, undo and request"`
	Name  string `json:"name" example:"Comedy Movies" doc:"The card's name, built from the facet and the seasonal calendar without the LLM"`
	Pitch string `json:"pitch" example:"Every comedy title in your library that no channel plays yet, on one channel." doc:"One sentence saying what the channel would be, built without the LLM; the counts are separate fields"`
	// Requested and RequestJobID say the caller's request for this idea is waiting for an admin.
	Requested    bool                 `json:"requested" doc:"The caller has requested this idea and it is waiting for approval"`
	RequestJobID string               `json:"requestJobId,omitempty" doc:"The waiting request's job, for its journey (/v1/proposal-jobs/{jobId})"`
	Facet        string               `json:"facet" enum:"genre,decade,holiday"`
	Value        string               `json:"value" doc:"The genre as the library spells it, the decade's first year ('1990'), or the holiday id"`
	Reason       channelIdeaReasonDTO `json:"reason"`
	Keys         []string             `json:"keys" doc:"Title keys, newest first, at most 100. The first four are the posters; artwork comes from /v1/images."`
	// Titles is Keys again, but with the name/year/library-presence a picker needs to show
	// each one individually — the manual/AI-off builder's facet chips (#1817, G2) let a person
	// add titles from a facet one at a time, which a bare key can't render. Same data
	// `request-channel-idea` already turns into a Proposal's lineup (IdeaLineup below); this
	// DTO just also exposes it for display before that request happens.
	Titles     []proposals.ProposalItem `json:"titles" doc:"Keys, with display fields, in the same order"`
	Movies     int                      `json:"movies"`
	Series     int                      `json:"series"`
	InLibrary  int                      `json:"inLibrary" doc:"Titles already in the library"`
	ToDownload int                      `json:"toDownload" doc:"Titles the idea would have to request. Library-grounded ideas need none."`
}

type listChannelIdeasOutput struct {
	Body struct {
		Ideas []channelIdeaDTO `json:"ideas"`
	}
}

type channelIdeaInput struct {
	IdeaID string `path:"ideaId" maxLength:"200" example:"genre:comedy"`
}

// ideasUser is the person whose hides a request reads or writes; ideas are personal because
// hides are, so a break-glass API token (no person) gets none.
func (s *Handlers) ideasUser(ctx context.Context) (string, error) {
	if s.store == nil {
		return "", httpcore.FeatureNotConfigured("Channel ideas unavailable", "The persistence service is not configured.")
	}
	userID := httpcore.UserIDFrom(ctx)
	if userID == "" {
		return "", httpcore.Unauthorized("Not signed in", "Channel ideas belong to a person. Sign in, or use a paired device.")
	}
	return userID, nil
}

func (s *Handlers) listChannelIdeas(ctx context.Context, _ *struct{}) (*listChannelIdeasOutput, error) {
	userID, err := s.ideasUser(ctx)
	if err != nil {
		return nil, err
	}
	built, labels, err := s.buildChannelIdeas(ctx, userID)
	if err != nil {
		return nil, err
	}
	requested, err := s.requestedIdeas(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := &listChannelIdeasOutput{}
	out.Body.Ideas = make([]channelIdeaDTO, 0, len(built))
	for _, idea := range built {
		dto := channelIdeaToDTO(idea, labels)
		dto.RequestJobID = requested[idea.ID]
		dto.Requested = dto.RequestJobID != ""
		out.Body.Ideas = append(out.Body.Ideas, dto)
	}
	return out, nil
}

// buildChannelIdeas builds the caller's ideas (their hides left out) and returns the seasonal
// calendar's display labels by holiday id, which names and pitches read.
func (s *Handlers) buildChannelIdeas(ctx context.Context, userID string) ([]ideas.Idea, map[string]string, error) {
	if s.ideaLibrary == nil {
		return nil, nil, httpcore.NotImplemented("Channel ideas aren't available", "Connect your media library in Settings to get channel ideas.")
	}
	items, err := s.ideaLibrary.IdeaItems(ctx, httpcore.RoleFrom(ctx) != httpcore.RoleAdmin)
	if err != nil {
		return nil, nil, httpcore.ProblemWithCause(http.StatusBadGateway, "Couldn't load channel ideas",
			"The media library didn't answer. Check the connection in Settings and try again.", err)
	}
	hidden, err := s.store.HiddenIdeas(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	onChannel, err := s.keysOnChannels(ctx)
	if err != nil {
		return nil, nil, err
	}
	now := s.clock()
	cal := s.holidayCalendar()
	var holidays []ideas.Holiday
	for _, h := range schedule.UpcomingHolidays(now, ideaHolidayHorizon, cal) {
		holidays = append(holidays, ideas.Holiday{ID: h.ID, Start: h.Start, End: h.End})
	}
	vocab := cal.Vocab()
	labels := map[string]string{}
	for _, d := range vocab.Definitions() {
		labels[d.ID] = d.Label
	}
	built := ideas.Build(ideas.Input{Library: items, OnChannel: onChannel, Holidays: holidays, Vocabulary: vocab, Hidden: hidden, Now: now})
	return built, labels, nil
}

// requestedIdeas maps each idea the caller has requested, and that still waits for approval, to
// that request's job. Once an admin decides it, the idea is requestable again: approved, its
// titles are on a channel; denied, the person may ask again.
func (s *Handlers) requestedIdeas(ctx context.Context, userID string) (map[string]string, error) {
	waiting, err := s.store.ListProposalsByStatus(ctx, proposals.Submitted)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, p := range waiting {
		if p.CreatedBy != userID {
			continue
		}
		if p.Body.FromIdea != "" {
			out[p.Body.FromIdea] = p.JobID
		}
	}
	return out, nil
}

type requestChannelIdeaOutput struct {
	Body struct {
		JobID string `json:"jobId" doc:"The request's job; its journey is /v1/proposal-jobs/{jobId}"`
	}
}

func (s *Handlers) requestChannelIdea(ctx context.Context, in *channelIdeaInput) (*requestChannelIdeaOutput, error) {
	userID, err := s.ideasUser(ctx)
	if err != nil {
		return nil, err
	}
	if u, ok := httpcore.UserFrom(ctx); ok && u.Role == identitystore.RoleAdmin {
		return nil, httpcore.Problem(http.StatusForbidden, "Channel ideas are for members",
			"Requests go to an admin for approval. As an admin, make the channel yourself from the guide.")
	}
	if s.suggest == nil {
		return nil, httpcore.FeatureNotConfigured("Channel requests unavailable", "The request queue isn't running on this server.")
	}
	out := &requestChannelIdeaOutput{}
	requested, err := s.requestedIdeas(ctx, userID)
	if err != nil {
		return nil, err
	}
	if jobID := requested[in.IdeaID]; jobID != "" {
		out.Body.JobID = jobID
		return out, nil
	}
	built, labels, err := s.buildChannelIdeas(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, idea := range built {
		if idea.ID != in.IdeaID {
			continue
		}
		name, pitch := ideas.Describe(idea, labels[idea.Reason.HolidayID])
		built := proposals.Proposal{
			ChannelName: name, FromIdea: idea.ID, Lineup: IdeaLineup(idea.Titles), Rationale: pitch,
			// Every title is already in the library: nothing to download.
			Scores: proposals.Scores{AvailabilityRatio: 1},
		}
		// The name is the request's brief, as a typed brief is for a member's own request: Your
		// requests and the approval queue title the request with it (#1659 web mock).
		jobID, err := s.suggest.SubmitBuilt(ctx, proposals.Intent{Description: name}, built, userID)
		if err != nil {
			return nil, err
		}
		out.Body.JobID = jobID
		return out, nil
	}
	return nil, httpcore.NotFound("Idea not available", "That idea isn't available any more. Refresh Home for today's ideas.")
}

type submitManualChannelBody struct {
	Name        string                   `json:"name" maxLength:"200" doc:"The channel's name, as the person typed it or the chosen starter template filled it"`
	Description string                   `json:"description,omitempty" maxLength:"2000" doc:"A one-line reason, shown on the review card where the LLM's rationale would otherwise go"`
	Lineup      []proposals.ProposalItem `json:"lineup" maxItems:"1000" doc:"Every title the person picked, from the library or a direct search; re-checked against the library server-side"`
}

type submitManualChannelInput struct {
	Body submitManualChannelBody
}

// submitManualChannel is the manual/AI-off builder's one write (#1817, G2): a hand-picked
// lineup, re-grounded, through the SAME submit->approve gate as every other proposal. It
// never creates a channel by itself — SubmitBuilt below records it "submitted" and runs the
// identical auto-approval consideration idea-requests already use.
func (s *Handlers) submitManualChannel(ctx context.Context, in *submitManualChannelInput) (*requestChannelIdeaOutput, error) {
	userID, err := s.ideasUser(ctx)
	if err != nil {
		return nil, err
	}
	if s.suggest == nil {
		return nil, httpcore.FeatureNotConfigured("Channel requests unavailable", "The request queue isn't running on this server.")
	}
	if s.approver == nil {
		return nil, httpcore.FeatureNotConfigured("Channel requests unavailable", "The approval gate isn't running on this server.")
	}
	name := strings.TrimSpace(in.Body.Name)
	if name == "" {
		return nil, httpcore.BadRequest("Name this channel", "Give the channel a name before continuing.")
	}
	if len(in.Body.Lineup) == 0 {
		return nil, httpcore.BadRequest("Choose at least one title", "Pick a title from your library or search before continuing.")
	}
	lineup, acquisitions, err := s.approver.ResolveManualLineup(ctx, in.Body.Lineup)
	if err != nil {
		return nil, httpcore.BadRequest("Couldn't check those titles", err.Error())
	}
	total := len(lineup) + len(acquisitions)
	if total == 0 {
		return nil, httpcore.BadRequest("Choose at least one title", "Pick a title from your library or search before continuing.")
	}
	built := proposals.Proposal{
		ChannelName: name, Manual: true, Lineup: lineup, Acquisitions: acquisitions, Rationale: in.Body.Description,
		Scores: proposals.Scores{AvailabilityRatio: float64(len(lineup)) / float64(total)},
	}
	jobID, err := s.suggest.SubmitBuilt(ctx, proposals.Intent{Description: name}, built, userID)
	if err != nil {
		return nil, err
	}
	out := &requestChannelIdeaOutput{}
	out.Body.JobID = jobID
	return out, nil
}

// IdeaLineup turns an idea's library titles into proposal items, in the idea's order (newest
// first). Each carries the id its key names, which is what grounds it for the approval gate.
func IdeaLineup(titles []ideas.Item) []proposals.ProposalItem {
	out := make([]proposals.ProposalItem, 0, len(titles))
	for _, it := range titles {
		if len(it.Keys) == 0 {
			continue
		}
		mt, provider, id, ok := provision.ParseKey(it.Keys[0])
		if !ok {
			continue
		}
		item := proposals.ProposalItem{MediaType: mt, Name: it.Name, Year: it.Year, InLibrary: true, Genres: it.Genres}
		if provider == "tvdb" {
			item.TVDBID = id
		} else {
			item.TMDBID = id
		}
		out = append(out, item)
	}
	return out
}

// keysOnChannels is every key on a channel that is, or will be, airing. A detached channel's
// lineup no longer plays, so its titles count as unaired again.
func (s *Handlers) keysOnChannels(ctx context.Context) (map[provision.Key]bool, error) {
	channels, err := s.store.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := map[provision.Key]bool{}
	for _, ch := range channels {
		if ch.Status == schedule.StatusDetached {
			continue
		}
		for _, e := range ch.Lineup {
			out[e.Key] = true
		}
	}
	return out, nil
}

func channelIdeaToDTO(idea ideas.Idea, holidayLabels map[string]string) channelIdeaDTO {
	keys := make([]string, 0, len(idea.Keys))
	for _, k := range idea.Keys {
		keys = append(keys, string(k))
	}
	reason := channelIdeaReasonDTO{Kind: string(idea.Reason.Kind), Count: idea.Reason.Count}
	if idea.Reason.Kind == ideas.ReasonHoliday {
		reason.HolidayID, reason.HolidayLabel = idea.Reason.HolidayID, holidayLabels[idea.Reason.HolidayID]
		reason.StartsAtMs, reason.EndsAtMs = idea.Reason.StartsAt.UnixMilli(), idea.Reason.EndsAt.UnixMilli()
	}
	name, pitch := ideas.Describe(idea, holidayLabels[idea.Reason.HolidayID])
	return channelIdeaDTO{
		ID: idea.ID, Name: name, Pitch: pitch, Facet: string(idea.Facet), Value: idea.Value, Reason: reason, Keys: keys,
		Titles: IdeaLineup(idea.Titles), Movies: idea.Movies, Series: idea.Series, InLibrary: idea.Movies + idea.Series,
	}
}

func (s *Handlers) hideChannelIdea(ctx context.Context, in *channelIdeaInput) (*struct{}, error) {
	userID, err := s.ideasUser(ctx)
	if err != nil {
		return nil, err
	}
	return nil, s.store.HideIdea(ctx, userID, in.IdeaID, s.clock().UTC())
}

func (s *Handlers) unhideChannelIdea(ctx context.Context, in *channelIdeaInput) (*struct{}, error) {
	userID, err := s.ideasUser(ctx)
	if err != nil {
		return nil, err
	}
	return nil, s.store.UnhideIdea(ctx, userID, in.IdeaID)
}
