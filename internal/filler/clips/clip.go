// Package clips is the clip catalog's value model (design §10): what a clip is, where it may
// be placed, who it suits, its broadcast geography, and its airing aggregates. The core store
// persists these values and playout airs them; internal/filler, which discovers, prepares and
// schedules clips, builds on them. Dependencies point that way only: this package imports no
// Loomarr package, and the core store no longer imports filler to describe a clip (#1747).
package clips

import "time"

// Role is what a clip is (§10). A clip is NEVER a program — the scheduler places
// clips only as SlotFiller, never SlotProgram (the filler-never-a-program gate).
type Role string

const (
	// Unclassified means only that the exact filler role has not been established. Enrollment may
	// still give it a break-body Placement; it is never silently relabelled Commercial (§10).
	Unclassified Role = "unclassified"
	Commercial   Role = "commercial"
	Bumper       Role = "bumper"
	StationID    Role = "station_id"
	PSA          Role = "psa"
	Trailer      Role = "trailer"
	Interstitial Role = "interstitial"
	// Political is a campaign or issue ad, and News is a news or weather segment (#2037). Both
	// download and pass the floor like any clip, but a channel airs them only once it opts in; a
	// station's own news within the channel's radius is the exception (see filler's filterRoles).
	Political Role = "political"
	News      Role = "news"
)

// Valid reports whether r is one of the closed set of clip roles, Unclassified included.
func (r Role) Valid() bool {
	switch r {
	case Unclassified, Commercial, Bumper, StationID, PSA, Trailer, Interstitial, Political, News:
		return true
	default:
		return false
	}
}

// ValidConcrete reports whether r is a valid role that names what the clip is, so not Unclassified.
func (r Role) ValidConcrete() bool { return r != Unclassified && r.Valid() }

// Placement says where a Ready clip may be scheduled. It is deliberately separate from Role:
// selecting a source can authorize generic break-body use without claiming that unknown bytes are
// a commercial.
type Placement string

const (
	PlacementNotPlayable Placement = "not_playable"
	PlacementBreakBody   Placement = "break_body"
	PlacementBookend     Placement = "bookend"
)

// Audience is who a clip suits (§10). Matched to the channel (Saturday-morning
// cartoons → kids ads, not car insurance).
type Audience string

const (
	Kids      Audience = "kids"
	Family    Audience = "family"
	General   Audience = "general"
	LateNight Audience = "late_night"
)

// NameSource records where a clip's catalogue Name came from (#1988), so a viewer-facing surface
// can decide from provenance rather than from the name's shape whether it is copy or a file.
type NameSource string

const (
	// NameFromSource is a title the clip's source authored inside the media itself: a chapter
	// title that named a split segment.
	NameFromSource NameSource = "source"
	// NameFromSidecar is the title the source declared in the info-JSON sidecar beside the file.
	NameFromSidecar NameSource = "sidecar"
	// NameFromGrounded is a name Loomarr derived from grounded evidence: a brand, a quoted
	// transcript or on-screen excerpt, a category or era, or a model name tied to on-screen text.
	NameFromGrounded NameSource = "grounded"
	// NameFromCurated is a name a person wrote: an operator's edit in split review, or product copy.
	NameFromCurated NameSource = "curated"
	// NameFromFilename is the filename stem, or a name built from it. It identifies a file for an
	// operator and is never shown to viewers.
	NameFromFilename NameSource = "filename"
	// NameFromUnknown is a row whose provenance was never recorded: one migration 00134 could not
	// classify and no scan has relabelled since. "" reads the same way.
	NameFromUnknown NameSource = "unknown"
)

// Known reports whether the provenance was recorded as one of the values above. A value read
// from a hand-edited sidecar that is none of them is not.
func (s NameSource) Known() bool {
	switch s {
	case NameFromSource, NameFromSidecar, NameFromGrounded, NameFromCurated, NameFromFilename:
		return true
	default:
		return false
	}
}

// ShownToViewers reports whether a name with this provenance is viewer copy. A filename never is.
// An unrecorded provenance is not either; ViewerName falls back to the name's shape for it.
func (s NameSource) ShownToViewers() bool { return s.Known() && s != NameFromFilename }

// Clip is one filler item in the catalog (§10), scanned from FILLER_DIR.
//
// IDENTITY IS `Hash` (see the field below). This has moved three times, and the reasons
// are worth keeping because each move was forced by a real failure:
//
//  1. It was the Tunarr program uuid. §9.1 killed that for two reasons: internal playout
//     needs a playable INPUT and a uuid is not one (a channel could assemble a pod and then
//     have nothing to hand ffmpeg); and the dependency ran the wrong way — clips were
//     DISCOVERED by asking Tunarr to scan FILLER_DIR, so an install running internal playout
//     with no Tunarr had an empty catalog. The files were on Loomarr's own disk the whole time.
//  2. It became `Path`, relative to FILLER_DIR.
//  3. V38c moved it to the content hash: a path is unique only WITHIN a folder, so once many
//     watched folders were allowed, two clips at `ads/coke.mp4` collided and silently
//     overwrote one another.
type Clip struct {
	// Hash is the identity: the clip's sparse content hash (§10 V38c) — 64 hex characters.
	// Read it through `ID()` rather than directly; see that method.
	//
	// ⚠ **Identity moved off the path in V38c**, the third such change (§15's migration note
	// records all three). A path is only unique WITHIN a folder, so allowing many watched folders
	// made two clips at `ads/coke.mp4` collide and silently overwrite one another. Hashing the
	// bytes fixes that AND answers what a path cannot — *is this the same advert?* — which is
	// what lets intake skip duplicates instead of airing one twice in a break.
	Hash string
	// Path is the clip's LOCATION relative to the clip folder: `a3/f9/<hash>.mp4`, as intake
	// files it. Data, not identity.
	//
	// Relative, not absolute, deliberately: the clip folder differs between a host and a
	// container (~/clips vs /data/clips), and absolute paths would invalidate every row the first
	// time someone moves the mount.
	Path string
	// TunarrProgramID is the Tunarr program uuid, when Tunarr knows this clip. NO LONGER the
	// identity and legitimately empty: Tunarr-backed channels need it to build filler-lists,
	// while an install with no Tunarr simply has none. One catalog serves both backends —
	// internal playout reads Path, Tunarr reads this.
	TunarrProgramID string
	Name            string // display name: a source or sidecar title, a grounded name, or the filename stem
	// NameSource is where Name came from (#1988). Every writer of Name sets it; viewer surfaces
	// show Name only when it is not a filename (NameSource.ShownToViewers).
	NameSource NameSource
	Role       Role      // descriptive role; unclassified means unknown
	Placement  Placement // break_body | bookend | not_playable; committed by terminal readiness
	Era        int       // decade/year, e.g. 1994; 0 = untagged
	Audience   Audience  // kids | family | general | late_night; "" = untagged
	// AudienceGuess is true when one model's guess is all that stands behind Audience: no rule cue,
	// no operator, no listing and no second independent signal agrees (#3838 decision 7). The
	// store computes it on every read; a kids channel airs a kids or family clip only when it is
	// false. The zero value is "backed", so a fixture needs no evidence.
	AudienceGuess   bool
	GeographicScope GeographicScope
	Country         string // ISO 3166-1 alpha-2 when known
	Network         string // grounded broadcast network context
	Station         string // broadcast station directory id; a local clip is local to it
	AirDate         string // grounded YYYY-MM-DD broadcast date
	GeoEvidence     string // literal source evidence or "operator" correction attribution
	// Category is DERIVED from the taxonomy tags (§10 V45a): the primary product leaf of the
	// asserted tags, computed by the store on every read and never stored (#2323). ⚠ Never an
	// input — setting it on a clip passed to UpsertClip does nothing; tag the clip instead. "" = no
	// product tag (a clip tagged only `psa`/`christmas` has no product category, which is honest).
	Category string
	// Tags is the clip's DENORMALISED taxonomy tag set (§10 V45a): the full leaf+rollup expansion
	// from `clip_tags`, loaded alongside the row. This is the source of truth for curation matching
	// and selection; `Category` is derived from it. Empty for a clip the tagger has not reached.
	Tags []string
	// AssertedTags is the operator/classifier-authored subset of Tags. The remaining tags are
	// rollups derived from the taxonomy graph. Editors MUST round-trip this set, never Tags: saving
	// the full expansion would promote derived ancestors into assertions that survive graph edits.
	AssertedTags []string
	DurationMs   int64 // from ffprobe (the core probes now — §14 bundles it for playout)
	// AirStartMs and AirEndMs are the clip's air window (#3384): the part of the file that airs,
	// leaving out black that is also silent at either edge. AirEndMs zero means not measured, and
	// the clip airs whole. Read them through AirLengthMs; the file itself is never trimmed.
	AirStartMs int64
	AirEndMs   int64
	// Quality is the resolution label ("1080p", "480p"), derived from the probed video height
	// at scan time; "" for an audio-only clip or one scanned before quality existed.
	//
	// DISPLAY ONLY by default — an unconditional "prefer HD" rule would quietly starve the
	// era-accurate 4:3 commercials this whole subsystem exists to play, since the authentic
	// 1990s captures are exactly the low-resolution ones. V17c adds an OPT-IN minimum-quality
	// floor (default off) so an operator can exclude 240p rips without changing that default;
	// until then nothing reads this during selection.
	Quality string
	// License is the licence URL the SOURCE declared, carried from the clip's info-JSON sidecar
	// at scan time (SidecarLicense, V33) — e.g. "https://creativecommons.org/licenses/by-nc-sa/4.0/".
	//
	// ⚠ **"" means UNKNOWN, never "public domain".** About 92% of archive.org items declare no
	// licence at all (667 of 8362 measured in `classic_tv_commercials`), so an empty
	// value is the COMMON case and carries no permission. Nothing may treat it as one: this field
	// is a record of what a source claimed, not a rights determination, and it never gates
	// selection or playback.
	License string
	Source  string // provenance: filler-dir | tunarr-local | manual | …
	// Thumbnail is a path RELATIVE to the thumbnail cache dir; "" = not generated yet, which
	// renders as no image rather than a broken one. The bytes live on disk, not in the row —
	// they are regenerable from the source file, and thousands of them in a table that rides
	// the §16 backup would bloat every backup and every V11 migration (see 00017).
	Thumbnail string
	// Preview is a path RELATIVE to the preview cache dir; "" = not generated yet, which renders
	// as the still thumbnail rather than as a broken image (V39).
	//
	// ⚠ Stored rather than derived from Thumbnail. The two are almost always the same stem with a
	// different extension, which is what makes derivation tempting — and wrong, because the two
	// ffmpeg passes fail independently. A derived path would assert a file exists whenever the
	// STILL succeeded, so a clip whose preview render failed would render a broken image on hover
	// instead of simply not having one.
	Preview string
	// ThumbImageHash / HoverImageHash are the image-service identities of the same two assets
	// (§22, V52 phase 6); "" = not ingested yet.
	//
	// ⚠ **They coexist with Thumbnail/Preview during the migration window rather than replacing
	// them**, because those still point at real files the existing /v1/filler routes still serve,
	// and the phase-8 backfill reads them to find artwork that predates this. Dropping them now
	// would strand every clip that has not re-rendered — which is all of them the moment this
	// lands. The pair retires in phase 8, once nothing reads it.
	//
	// ⚠ The two hashes are SEPARATE for the same reason Preview is stored rather than derived
	// from Thumbnail: the still and the animation are ingested independently, so either can be
	// present without the other. Deriving one from the other would assert bytes exist that do not.
	ThumbImageHash string
	HoverImageHash string
	// Language is what the detection job heard, and it has THREE meaningful states (§10 V40,
	// migration 00036):
	//
	//	""      NOT YET CHECKED — the job has not reached this clip. Never a reason to reject.
	//	"none"  CHECKED, and there is no speech to judge. A wordless visual spot. ALWAYS KEPT.
	//	"en"/…  CHECKED, and this is what was heard.
	//
	// ⚠ The ""-vs-"none" distinction is load-bearing. Both mean "we are not rejecting this", which
	// is exactly what makes them tempting to merge — and merging them makes a clip whose detection
	// FAILED (whisper unrunnable, hosted key missing) indistinguishable from one that genuinely has
	// no dialogue. A silent advert is often the best filler; a failed detection is a retry.
	Language string
	// PlayCount / LastPlayedAt are written from PLAYOUT, never from pod assembly (see 00017).
	//
	// ⚠ Only INTERNAL playout can report these. A Tunarr-backed channel airs its filler
	// through Tunarr, which never tells us, so its clips stay at zero forever — "0 plays" and
	// "not counted here" are different facts and a UI must not conflate them.
	PlayCount    int64
	LastPlayedAt time.Time
	// Brand is the advertiser the clip is FOR — "Kellogg's", "Ford" (§10 V44). Free text, not an
	// enum: the set of advertisers is open in a way the category set is not.
	//
	// ⚠ GROUNDED like era, and for the same reason. A brand is accepted only when it appears
	// literally in a text signal (filename, sidecar, or the persisted Transcript) or in the
	// VisibleText a vision pass read off the frame — never inferred from a category or a tone. An
	// ungrounded brand is dropped, not persisted: "" is the honest common case, and a fabricated
	// advertiser is exactly the confidently-wrong metadata §8's grounding rule exists to keep out.
	Brand string
	// Transcript is the clip's spoken text, when it has been transcribed (§10 V44) — persisted here
	// rather than discarded after tagging (the splitter produced it and threw it away pre-V44).
	//
	// It is BOTH a searchable metadata field AND the richest input the tagger gets: a cereal advert
	// with an empty source description still SAYS "Kellogg's", which is the only place a brand or
	// era can be grounded for such a clip. "" has two meanings the transcribe job distinguishes the
	// same way the language gate does — not-yet-transcribed vs transcribed-and-wordless — but the
	// clip row does not need to; a wordless clip simply carries no transcript and is tagged from its
	// other signals.
	Transcript string
	// VisibleText is the on-screen text a vision pass read off the keyframes (§10 V44) — a logo, a
	// product name, a "1987" burned into the corner.
	//
	// ⚠ This is what makes vision AUDITABLE, and it is load-bearing, not display trivia. A brand or
	// era the vision model asserts is grounded only if it is supported by text the model also says
	// it can SEE here — reading "KELLOGG'S" off a box grounds the brand exactly as a year in the
	// filename grounds the era. A vision-proposed tag with no VisibleText backing does not persist.
	VisibleText string
	// RemovedAt tombstones a clip the operator removed from the catalog (V35). Zero = present.
	//
	// ⚠ A tombstone rather than a DELETE because `clips` is a synced CACHE of FILLER_DIR: the
	// next scan finds the file still there and puts the row back, so a removed clip would
	// reappear minutes later. The file itself is never touched — nothing in Loomarr deletes an
	// operator's media, and the action says remove from the CATALOG.
	//
	// Removed clips are excluded from listings and from pod assembly by DEFAULT (opt-in to see
	// them), which is the safe polarity: pod assembly loads the catalog with a zero filter.
	RemovedAt time.Time
	// Held marks a clip that is recorded but NOT in the playable catalog (§10 V38). It is not
	// matched into a pod, not attached to a filler-list, and not counted as coverage — it is
	// waiting for processing and terminal readiness or rejection. Every new non-composite clip
	// starts held; the terminal-ready transaction is the only path that clears it.
	//
	// Held clips are excluded from listings and pod assembly by DEFAULT (opt-in to see them),
	// the same polarity as RemovedAt and for the same reason: pod assembly loads the catalog
	// with a zero filter, so the safe state has to be the zero value.
	Held bool
	// IsComposite marks a clip that is a RECORDED BREAK — many adverts in one file, like
	// "KCPQ/Fox commercials, 5/28/1996" (§10 V45). A composite is NOT airable: it is excluded from
	// pod assembly exactly like Held/RemovedAt, because airing a 16-minute block as one "commercial"
	// is the bug this flag removes. Its SEGMENTS (produced by splitting) are the airable clips.
	//
	// ⚠ A distinct axis from Role, deliberately. A composite's segments are commercials/bumpers/PSAs;
	// the composite itself is a CONTAINER. Overloading Role with a `composite` value would force every
	// `filterRoles` call site to special-case it — which is how a container leaks into a pod. A
	// boolean the pod filter excludes ONCE (the same polarity as Held) is the safe shape.
	IsComposite bool
	// ParentHash is the identity of the COMPOSITE this clip was split out of (§10 V45), or "" for a
	// clip that is not a split segment (a hand-dropped single advert, or a composite itself).
	//
	// ⚠ This is the lineage V45 keeps that V34 threw away. V34 deleted the compilation on confirm
	// ("its identity is a path that now means twenty clips"); V45 keeps the parent as a composite and
	// points each segment back at it. That is what makes "which break did this advert air in?"
	// answerable (channel theming needs it), a re-split possible (detection improves), and the
	// parent's broadcast context (network/station/date) inheritable by every segment for free.
	ParentHash string
	// Variants are the hashes of other versions of the same ad — a cut-down, an alternate ending, a
	// different voiceover (#2033). Loaded for pod assembly only: a break never carries two versions
	// of one ad, and an airing of any version rests them all.
	Variants []string
}

// IsSegment reports whether a clip was split out of a composite (§10 V45) — it has a parent.
func (c Clip) IsSegment() bool { return c.ParentHash != "" }

// AirWindow is where the clip starts airing in its file and how long it airs (#3384). An
// unmeasured window, or one that does not fit inside the file, airs the whole file: a bad window
// must cost the trim, never the ad.
func (c Clip) AirWindow() (startMs, lengthMs int64) {
	if c.AirEndMs <= c.AirStartMs || c.AirStartMs < 0 || (c.DurationMs > 0 && c.AirEndMs > c.DurationMs) {
		return 0, c.DurationMs
	}
	return c.AirStartMs, c.AirEndMs - c.AirStartMs
}

// AirLengthMs is how long the clip occupies a break: its air window's length.
func (c Clip) AirLengthMs() int64 {
	_, length := c.AirWindow()
	return length
}

// ID returns the clip's identity.
//
// ⚠ **This method is why V38c's identity change was one line.** It was written as a method rather
// than direct field access precisely so identity could move without touching every call site —
// and it paid for itself twice: `Path` when identity was the location, `Hash` under
// content addressing (§10 V38c). Call sites that only need "the id" never had to know.
func (c Clip) ID() string { return c.Hash }

// Tagged reports whether a clip has the metadata pod matching needs (§10). An
// untagged clip can't be era/audience-matched, so it's only usable as a generic
// bumper/flex fill, never as a matched commercial.
//
// ⚠ `Category` here is the DERIVED product-leaf shadow of the taxonomy tags (§10 V45a), so
// `Category != ""` means "has at least one product tag". A clip tagged only on non-product axes
// (`psa`, `christmas`) is correctly NOT "tagged" for matched-commercial purposes.
func (c Clip) Tagged() bool {
	return c.Era > 0 && c.Audience != "" && c.Category != ""
}

// NeedsDetails reports whether a clip is a commercial missing a match tag — the AI-tagging job's
// work list and the Library's caution "Needs details" chip (§10).
//
// ⚠ Commercial-only on purpose: bumpers, station ids and PSAs serve their bookend role without
// era/audience/category, so an untagged one is complete, not an exception.
//
// ⚠ THE predicate. The store's UntaggedOnly SQL (`needsDetailsWhere` in internal/platform/store/clipstore/clips.go)
// is this rule in SQL, and a conformance test over both backends pins that the two select the same
// clips. Change one, change the other in the same commit.
func (c Clip) NeedsDetails() bool {
	return c.Role == Commercial && !c.Tagged()
}

// EffectivePlacement returns an explicitly committed placement when present. A zero Placement on
// an in-memory/domain value derives the natural placement of a known role; persisted rows use the
// explicit not_playable default until terminal readiness commits otherwise.
func (c Clip) EffectivePlacement() Placement {
	if c.Placement != "" {
		return c.Placement
	}
	switch c.Role {
	case Bumper, StationID:
		return PlacementBookend
	case Commercial, PSA, Trailer, Interstitial, Political, News:
		return PlacementBreakBody
	default:
		return PlacementNotPlayable
	}
}

// IsBumper reports whether a clip can serve as a pod bookend (§10 pod structure: intro bumper →
// break body → return bumper).
func (c Clip) IsBumper() bool { return c.EffectivePlacement() == PlacementBookend }

// ⚠ `Clip.decade()` was deleted here (V51f). It bucketed a clip to its containing decade for the
// ladder's widened rung, and that rule could not generalise to a RANGE: a range already spanning
// 1990–1999 snaps to itself, so the widened rung would collapse into `exact` exactly when the
// operator asked for a decade. `EraRange.Widened` — ten years at each end — replaces it and is
// strictly wider than `exact` for every range, which is what a fallback rung has to be.

// GeographicScope is the broadcast reach a clip's geography describes (§10).
type GeographicScope string

const (
	GeographicUnknown  GeographicScope = "unknown"
	GeographicNational GeographicScope = "national"
	GeographicLocal    GeographicScope = "local"
)

// AiringHistoryAge is how far back the household's airings are kept whole: supply sizes the pool
// from the longest evening in them (#2035).
const AiringHistoryAge = 8 * 7 * 24 * time.Hour

// Airing is one watched airing of a clip on any of the household's channels: when it aired (its
// scheduled start) and when playout recorded it. The two differ: playout records a clip as it
// resolves it, up to its run-ahead before the clip airs, or later when a viewer tunes in mid-clip.
// Playout writes it through the core store; filler's pod assembly reads it (§10 rotation), and
// supply sizes the pool from the household's evenings in it (#2035).
//
// The store keeps every airing younger than AiringHistoryAge, and a clip's newest few beyond it.
type Airing struct {
	ChannelID  string
	ClipHash   string
	AiredAt    time.Time
	RecordedAt time.Time
}

// Wear is how much of an ad a household has before it is worn and makes way for a fresh one (#5154).
// Either is enough, and a zero one never is.
type Wear struct {
	// Airings is how many times it was watched.
	Airings int
	// Listed is how long it was on a Tunarr channel's filler list, where Loomarr cannot see what airs.
	Listed time.Duration
}

// Out reports whether an ad with this many airings and this long on a list is worn.
func (w Wear) Out(airings int64, listed time.Duration) bool {
	return w.Airings > 0 && airings >= int64(w.Airings) || w.Listed > 0 && listed >= w.Listed
}

// Turnover is what the ad sets go by to change the ads they hold (#5154).
type Turnover struct {
	// Worn is the clips the household has had enough of (Wear), which make way for a fresh one, by hash.
	Worn map[string]bool
	// Fresh is the clips that have not taken a place in an ad set yet, by hash. Taking a worn clip's
	// place lets that clip go, and a clip does so at most once.
	Fresh map[string]bool
}

// TranscriptNone is the sentinel a wordless clip records (§10 V44) — the transcript column's
// analogue of the language gate's language.None.
//
// ⚠ **A NON-EMPTY marker is load-bearing.** The transcript column has the same two meanings
// `language` does — "not yet transcribed" and "transcribed, wordless" — and the row default for
// BOTH is `""`. Recording a literal `""` for a silent clip could not distinguish them, so every
// pass would re-run Whisper on every wordless clip forever, ~341s each under QEMU.
//
// It is deliberately a bracketed marker, not real speech, so a search over transcripts never
// surfaces it as content and the tagger — which reads `Transcript` as a text signal — sees a token
// it will not ground a brand or era on. A wordless clip must still be tagged from its OTHER
// signals (its filename, its sidecar, or the vision rung), never from this placeholder.
//
// ⚠ **A documented tension with 00038's column note**, surfaced rather than papered over: that
// migration says the row stores `""` for a wordless clip and "does not need to tell [the two
// meanings] apart". Both cannot hold. This resolves it toward the never-re-run guarantee the same
// migration states as its whole point.
const TranscriptNone = "[no speech]"
