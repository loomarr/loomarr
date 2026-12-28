# Loomarr

Loomarr turns a natural-language channel intent into a live, self-maintaining TV channel:
it suggests a lineup, acquires what is missing, schedules it with commercial breaks, and
converges it on Loomarr's internal playout or an optional Tunarr backend.

This file is a **glossary and nothing else** — what each word *means*. It deliberately holds
no behavior, no endpoints, and no decisions.

⚠ **The design docs remain the single source of truth** for how the system behaves:
`docs/design/`, plus the `docs/design.md` sections not yet moved there. Their old numbered
sections (`§7`, `§11`, …) are cited from thousands of places in the code, and the
`docs/design/` index maps each number to the doc that now owns it. Where a
term's *behavior* matters, the § reference next to it is the authority. This file provides one
place to look up a term without loading the much larger behavior specification.

## Language

### Content and acquisition

**Title**:
A unit of content the app wants — one movie or one series. Identity is always an external
provider id, never a name string (§3).
_Avoid_: item, content. A Media Item is the distinct inventory node below, not a synonym for Title.

**Key**:
The stable identity string derived from a Title, identical whether it came from a suggestion
or a webhook: `series:tvdb:<id>`, else `<mediatype>:tmdb:<id>` (§3).
_Avoid_: id, slug

**Record**:
The persisted provisioning state of one Key — its state, library item id, deadline, attempts
and last error (§3).
_Avoid_: row, entity

**Provisioning state**:
Where a Record sits on its way into the library: `wanted` → `requested` → `downloading` →
`available`, or `unavailable` when it gave up (§4). Only `available` is schedulable.
_Avoid_: status (reserved for Proposals and Jobs), download state

**Library**:
Loomarr's own record of what the household owns, built by its scanner from the media folders
(#2151, decision 0046). Presence, search, episodes and item metadata are read from the `library_*`
tables, which key titles by inventory item id (`inventory_item_id`). In code it is the
`internal/library` area.
_Avoid_: catalog (a metadata provider's capability), media server (a different thing, below)

**Media server**:
The operator's Emby or Jellyfin. Loomarr reads no catalog from it: it signs members in and lists
accounts for import, names the media folders and the metadata language, and hosts the Live TV that
channels are published to. In code it is `internal/library/mediaserver`; its settings keep their
`library.*` keys, and a media-server id keeps the name `item_id` or `library_id`.
_Avoid_: Library (for the server), Emby or Jellyfin except where the two differ

**Media Inventory**:
Loomarr's durable, provider-neutral knowledge of Media Items, Media Sources, Origins, and current
Observations. It retains broad safe metadata for future consumers; it is not an audio cache and its
presence never authorizes scheduling or playout.
_Avoid_: metadata cache, Library cache

**Media Item**:
One canonical metadata-bearing inventory node. It may be structural (series, season, collection),
playable (movie, episode, extra), or a future kind. Playability comes from having a usable Media
Source, not from the item kind. A Title may link to a Media Item but is not replaced by it.
_Avoid_: Title, programme

**Media Source**:
One concrete playable representation of a Media Item, such as a Library-served original, mapped
local file, or future scanner-discovered file. An item may have zero or many sources.
_Avoid_: stream URL, Path

**Origin**:
The exact authority and stable external identity from which Loomarr learned an inventory item or
source. Cross-Origin merging requires grounded provider identifiers or an explicit link; a name or
filename is never identity.
_Avoid_: provider id (one fact an Origin may carry)

**Observation**:
A versioned, time-stamped, provenance-bearing set of facts imported or measured for an exact item or
source revision. Missing means unknown and remains distinct from an explicitly observed empty value.
_Avoid_: metadata blob, cache entry

**Source Access**:
The transient adapter that opens a resolved Media Source as a local or authenticated HTTP input.
Inventory persists only a protected locator; credentials and authenticated URLs never enter an
Observation, readiness index, publication metadata, or diagnostics.
_Avoid_: source URL, persisted input

**Acquisition**:
A pick that is not in the Library yet and must be requested through Seerr → Sonarr/Radarr.
The opposite of an in-library pick, which is free and instant.
_Avoid_: download, request (a request is the downstream act, not the pick)

### Suggestion and approval

**Intent**:
The operator's natural-language description of a channel — the input to the Suggester.
_Avoid_: prompt, query, description

**Channel Concept**:
An inert, evidence-backed draft Intent that Loomarr recommends an operator might choose to build.
It is not a Proposal and carries no approval, acquisition, or Channel authority.
_Avoid_: recommendation (the act, not the artifact), suggestion, template, proposal

**Development Corpus**:
A digest-pinned synthetic split used to change or diagnose an AI prompt, schema, or transport. It is
disjoint from certification evidence and cannot support a ship claim.
_Avoid_: test set, holdout, certification corpus

**Proposal Job**:
One caller-owned durable execution of an Intent. Its id is the correlation spine for generation,
the optional Proposal it produces, and the intent-bound Channel created on approval. A Proposal Job
may have multiple execution Attempts after worker-loss recovery or an admin's edit of the pending
Proposal, but it is never the Proposal itself. A channel Refine or re-curation is a new Proposal Job
that names the Channel, never a re-run of the Job that created it.
_Avoid_: request, suggestion, generation job, Proposal

**Proposal Job Attempt**:
One leased execution of a Proposal Job, identified by the Proposal Job id plus a monotonically
increasing attempt number. Attempts finish as `succeeded`, `failed`, or `interrupted`; an expired
`running` attempt is durably interrupted before its replacement is claimed.
_Avoid_: retry (an operator retry creates a new Proposal Job; recovery creates a new Attempt)

**Proposal**:
The Suggester's grounded answer to an Intent: a lineup of picks plus an extracted policy.
Statuses are `submitted`, `approved`, `denied` (§7, §8).
Lives at `/v1/proposals*`; every operationId is `*-proposal(s)`.
_Avoid_: suggestion, recommendation, plan

**First-channel Journey**:
The authoritative, caller-visible snapshot composed from one Proposal Job, its newest Proposal, and
its intent-bound Channel. It explains the current milestone and permitted next actions without
moving ownership of those domain records into a new mega-state-machine.
_Avoid_: wizard state, SSE state, workflow row

⚠ The routes said `/v1/suggestions` until V41 (retired-ok — named here to record the rename),
and one operationId (`submit-suggestion`) sat
among five `*-proposal` siblings in the same file — so one resource was submitted as a
"suggestion" and read, approved and denied as a "proposal". A glossary nothing follows is not a
glossary. `scripts/check-retired.sh` now guards the old path.

⚠ Two survivors are deliberate, and both are the VERB, not the artifact. The Proposal Job's
persisted `kind` is `"suggest"` (renaming it is a data migration, and the job is not the
proposal), and the SSE frame `"suggestion"` reports that job's PHASE — its Go→TS handler pairing
has no drift guard, so churning it is real risk for no glossary gain. The banned noun is the name
for the artifact; `internal/proposals/suggest` remains the package that produces one.

**Grounding**:
The rule that the model may only pick from candidates a Catalog operation actually returned this
run. An id the catalog never surfaced cannot enter a Proposal (§8).
_Avoid_: validation, filtering

**The approval gate**:
The rule that nothing spends real resources until an admin approves it. Acquisition happens
on approval, never on suggestion (§7).
_Avoid_: review, confirmation

**Refine**:
Re-running the Suggester against the Intent the Channel owns *plus* the channel's current
lineup, to adjust rather than replace it (§7, §8.2). It is a new Proposal Job that names the Channel.
_Avoid_: regenerate, retry

### Channels and programming

**Channel**:
A Loomarr-owned channel definition — identity, Lineup, and Policy — whose desired state is
materialized locally and, when Tunarr is selected, projected into a Tunarr channel. A Channel made
from a request owns that request's approved Intent and its requester, so neither depends on the
Proposal Job that produced it.
_Avoid_: station, feed

**Lineup**:
The ordered set of Titles a Channel draws from. Editing it is a whole-list replace, diffed
server-side (§7).
_Avoid_: playlist, schedule (a schedule is the time-bound result, not the source set)

**Movie collection**:
TMDB's authoritative `belongs_to_collection` franchise roster for related movies. It is a
review-time way to choose several ordinary Titles, not a persisted Lineup object and not a media
server collection (§7, §7.2).
_Avoid_: Library collection, playlist, model-inferred franchise

**Policy** (`ChannelPolicy`):
The per-channel programming rules: scope, audience, ordering, separation, seasonal, filler,
window (`programming-design.md` §2).
_Avoid_: config, settings (both mean the app-wide subsystem), preferences

**Operator-set**:
A Policy field an admin edited by hand. A later Proposal may not overwrite it — the audience
ceiling may still be tightened, never relaxed (`programming-design.md` §2).
_Avoid_: locked, pinned, dirty, overridden

**Provenance**:
Whether a scheduling rule was authored by the model (`llm`) or a person (`operator`). A refine
replaces the `llm` rules and preserves the `operator` ones.
_Avoid_: origin, author

**Pending slot**:
A Lineup entry whose Title is not `available`. It renders as flex to Tunarr and swaps to a
program in place only if that Title independently reaches `available` — so a manual edit can
never make unapproved content play (§7).
_Avoid_: placeholder, gap, empty slot

**Scheduler decision trace**:
The bounded, versioned record of how one `ComputeDesiredAt` run turned a Channel's approved
Lineup, live availability, Policy, and wall-clock into a cycle. It is current schedule evidence,
not the immutable evidence attached to the originating Proposal (§8; `programming-design.md` §8.4).
_Avoid_: proposal trace, rationale, chain-of-thought

### Commercials

**Clip**:
One piece of filler content. Identity is its **sparse content hash** — 64 hex characters, not
its path (§10 V38c). A file that moves within `FILLER_DIR` is the same Clip; two copies at
different paths are one Clip.
_Avoid_: commercial, ad, asset

**Composite**:
A Clip that is a *container* of other clips — "KCPQ/Fox commercials, 5/28/1996" — kept as the
parent after splitting. A Composite is **not airable**: it is excluded from selection, and its
Segments are what play (§10 V45).
_Avoid_: compilation, reel, source clip

**Segment**:
A Clip produced by splitting a Composite, carrying lineage back to its parent (§10 V45).
_Avoid_: cut, chunk, part

**Structure disposition**:
What the structure decision says about one interval of a Composite: `filler_candidate`,
`non_filler` or `unresolved`. It decides whether the span may become a Segment, never which kind
of filler it is. The exact role (commercial, PSA, …) belongs to the final Segment
(`docs/design/filler-structure.md`, #1069).
_Avoid_: role, kind (for this coarse answer)

**Taxon** (and **Tag**):
The clip vocabulary is a **forest of taxa on independent axes** — product, format, seasonal,
audience-cue — where a leaf tag like `beer` rolls up to `alcohol` and `drinks`. A Clip carries
a **set** of tags, not one category, so a curation rule can ask "is `cereal` a kind of food?"
A model's output is resolved against the vocabulary or dropped (§10 V45a).
_Avoid_: category (the flat 12-value string this replaced), genre, label

**Pod**:
An assembled commercial break — an ordered set of Clips inserted between programs (§10).
_Avoid_: break, ad block, interstitial

**Filler**:
Loomarr-owned non-program content as a whole. It lives in a Tunarr-local media source, never
in the operator's Library, so it structurally cannot leak into a programming Lineup (§10).
_Avoid_: bumpers, interstitials (both are *kinds* of filler, not the category)

**Ad set**:
The Clips that the Channels of one decade, audience, place and language share. A Channel spanning
several decades draws on each decade's Ad set. Bumpers and station IDs belong to a Channel, not to
an Ad set.
_Avoid_: pool (every Clip Loomarr holds), bundle, package

**Recipe**:
What an Ad set needs: how many commercials and how much other break material, and how much of it may
be one product category or one brand. Fetching seeks what a Recipe lacks, and a full budget keeps
what fills it.
_Avoid_: quota, mix, target list

**Enrollment authority**:
The durable record that a person chose a Filler Source or item for household use. It authorizes
Loomarr to prepare that material as Filler without asking for a second per-Clip approval.
_Avoid_: source trust, auto-admit, licence grant

**Needs-help task**:
One exceptional Filler choice whose answer changes durable product state. Routine processing,
optional enrichment, audit sampling, and machine recovery are not Needs-help tasks.
_Avoid_: review queue item, Attention task, Incoming item, work item

**Operational hold**:
A recorded condition that prevents automated filler work from progressing without changing the
semantic verdict. It is diagnostic state, not a Needs-help task.
_Avoid_: review, rejection, failed decision

**Processing stage**:
One named rung in the automatic work that prepares a Clip, such as checking the video or adding
details. Incoming may show the ordered stages as an explanation of work Loomarr has already done;
the stages are not a checklist for the household.
_Avoid_: task, job, review step, pipeline stage in user-facing copy

**Stage progress**:
An optional measured percentage inside the active Processing stage. It may reset when the next
stage begins and never claims how close the Clip is to Ready. When a stage cannot measure itself,
Stage progress is unknown rather than zero.
_Avoid_: Preparation progress, overall progress, percent Ready, ETA

**Preparation attempt**:
One durable run from Enrollment toward Ready. Automatic retries and bounded pass deferrals remain
inside the same attempt; an explicit restart begins a new attempt and records that reset.
_Avoid_: stage attempt, retry count, pipeline run

**Preparation progress**:
An optional server-owned, monotonic percentage across the applicable work in one Preparation
attempt. Completed and not-needed stages contribute once, measured Stage progress contributes only
inside the active stage, and Ready is exactly 100%. Unknown remains absent rather than becoming 0%.
_Avoid_: Stage progress, elapsed-time progress, browser-calculated progress

**Ready estimate**:
An optional approximate local time range until a Clip becomes Ready, derived from comparable
completed Preparation attempts and current queued work. It is omitted when evidence is stale or
insufficient, or while work is waiting, retrying, or needs a person.
_Avoid_: deadline, completion time, ETA promise

**Filler role**:
What kind of non-program item a Clip is: commercial, bumper, station ID, PSA, trailer,
interstitial, political ad, or news. The code, the API and the `clips.role` column all call it
`role` (#2323). A Filler role says nothing about Media quality or Airworthiness.
_Avoid_: kind, category, approval, suitability

**Placement**:
Where a Clip may be used in a break: break body, bookend, or not playable. Placement is a scheduling
fact; it is not a claim about the Clip's exact Filler role.
_Avoid_: role, category, admission

**Unclassified filler**:
A Clip whose exact Filler role is not known. It may still have an enrollment-grounded Placement;
`unclassified` never means “commercial” and is not itself a Filler role.
_Avoid_: commercial, generic filler, held clip

**Ready clip**:
An enrolled Clip whose required household runtime checks completed and whose playable bytes and
Placement were committed. Ready is the only state eligible for a Pod.
_Avoid_: filed, admitted, approved clip

**Enrichment axis**:
One independent descriptive question Loomarr may answer about a Clip after Enrollment, such as kind,
era, brand, target audience, geography, language, product, or presentation. Each axis has its own durable
completion and evidence state; there is no clip-wide “AI tagged” answer.
_Avoid_: tag pass, AI status, readiness check, safety axis

**Enrichment evidence**:
The exact, ranked provenance for one accepted Enrichment-axis answer: the source kind and reference,
producer and version, controlled-vocabulary version where applicable, confidence, and observation
time. Evidence describes why metadata is present; it never grants Airworthiness, Placement, or Ready.
_Avoid_: model output, approval, certificate

**Evidence rank**:
The closed precedence Loomarr uses when two grounded Enrichment-evidence records disagree. Operator
corrections outrank exact item evidence; exact item evidence outranks trusted source defaults; weak
inference cannot replace a stronger fact. Confidence compares evidence at the same rank and never
promotes a weaker source above a stronger one.
_Avoid_: confidence score, model vote, trust score

**Enrichment state**:
The durable answer for one Enrichment axis: `missing`, `complete`, `unsupported`, or `stale`.
`complete` may honestly contain no value when the applicable evidence was checked and found none;
`unsupported` may wake when a capability appears; `stale` requires re-evaluation after a relevant
producer or vocabulary change. Budget waits, retries, and provider failures are operational work
state rather than additional semantic values.
_Avoid_: pending review, Needs-help task, preparation state

**Context suggestion**:
A versioned hypothesis about a Clip's likely era or geography. Research derives a cited one from
bounded external context for a publicly sourced item; an **observation** is an uncited era guess
from the picture or from splitting a compilation, recorded only for a Clip with no verified era.
Cited research outranks an observation, and only cited research may project a country. It is
deliberately separate from Enrichment state: it cannot become a scheduling fact, readiness
decision, or accepted axis without stronger exact-item/content evidence or an operator correction.
_Avoid_: verified metadata, enrichment fact, scheduling tag

**Evidence packet**:
The small immutable set of titled citations Loomarr retrieved from one owned adapter and supplied to
an interpreter. The interpreter may cite only members of the packet and never chooses a fetch URL.
_Avoid_: browsing session, search result dump, model tool output

**Completed composite**:
A Composite whose conveyor work finished without making the container playable. Its confirmed
Segments continue independently toward Ready; the container itself never enters a Pod.
_Avoid_: Ready clip, filed reel, playable source

**Media quality**:
Whether a Clip is technically intact, complete, and presentable enough for its intended playout.
Media quality says nothing about the Clip's Filler role or Airworthiness.
_Avoid_: usable (too narrow), appropriate, safe

**Airworthiness**:
Whether a Clip is permitted for unattended playout under the operator's audience and content
policy. A recognized Filler role and acceptable Media quality never imply Airworthiness.
_Avoid_: appropriateness (too vague), safety (an overclaim), admission (the larger decision)

**Suitability flag**:
A closed, evidence-backed description of content relevant to Airworthiness, such as explicit
nudity or hateful language. It is an observation, not the policy verdict that consumes it.
_Avoid_: warning, rating, rejection reason

**Audience profile**:
A named policy that maps complete Suitability flags and context to an Airworthiness verdict for a
class of viewers, such as all-ages or general-audience. It is not a claim about what the content is.
_Avoid_: rating, safety level, maturity score

### Delivery

**Playout**:
Loomarr serving its own video streams, as opposed to delegating to Tunarr (§9.1).
_Avoid_: streaming, transcoding (transcoding is one step within playout)

**Reconcile**:
Bringing owned state to its desired form — a Channel's local schedule and optional Tunarr
projection, or the Library into Records. Always best-effort and repeatable; there is no manual
"rebuild" (§7, §9).
_Avoid_: sync, push, publish

**Image** (and **Rendition**):
Every picture in Loomarr — channel icon, clip still, TMDB poster — is one **Image** travelling
one pipeline; a **Rendition** is a particular size and format of it (§22). Callers hand bytes
or a URL and receive an Image; they ask for a Rendition and receive a file. Nothing outside
that package knows the disk layout, the hash, the format ladder, or which encoder ran.
_Avoid_: thumbnail, asset, poster (all are Renditions of an Image)

**Image worker**:
The required Rust process behind the Image service's one rendering seam (§22). It validates and
interprets pixels and writes unpublished Renditions; Go still owns Image identity, policy, and
publication. It is an implementation detail shipped in the Loomarr container, not a sidecar or an
optional integration.
_Avoid_: image service (that includes the Go-owned domain), daemon, fallback

### Filler sources and capacity

**Filler Provider**:
An external system through which Loomarr can discover or acquire filler, such as Archive.org or
YouTube. A Provider can expose many Sources. Pausing it stops work through every Source beneath it
without changing which Sources the operator individually enabled.
_Avoid_: Source, collection, parent Source

**Filler Source**:
One operator-registered acquisition target, such as an Archive.org collection, YouTube channel or
playlist, watched folder, or media-server library. Registration records where Loomarr may look; it
does not establish Airworthiness or admission for anything found there. Any Provider-declared
licence is passive provenance metadata, not a runtime decision or gate.
_Avoid_: Provider, feed, catalog

**Source suggestion**:
An unselected discovery shortcut for a possible Filler Source. It becomes a Source only when the
operator adds it, and its presence never grants acquisition or admission authority.
_Avoid_: default Source, enabled Source, approved Source

**Source resolution**:
Server verification that typed input or a Source suggestion identifies one canonical Provider
target. Resolution creates no Source and grants no acquisition or admission authority.
_Avoid_: registration, search result, approval

**Automatic download policy**:
The effective interval and per-check clip limit Loomarr applies to one enabled Filler Source. A
Source may inherit the installation defaults, override them, or opt out of automatic downloads
while remaining available for search and deliberate checks.
_Avoid_: fetch cron, task schedule, Source switch

**Source check**:
One successful listing of a Filler Source for available items, whether or not it finds or queues a
new Clip. This is distinct from a successful fetch, which brought at least one item into Loomarr.
_Avoid_: fetch, scan

**Provider-declared licence metadata**:
The exact licence value or URL a Provider reports for a Source or item. Loomarr preserves it for
optional provenance details; presence, absence, or content never changes acquisition, screening,
admission, readiness, or playback.
_Avoid_: rights authority, approval, eligibility, permission

**Storage allowance**:
The most Loomarr-managed filler storage that unattended work may use on a filesystem. Reaching it
pauses automatic acquisition without deleting retained media.
_Avoid_: free space, disk capacity, quota (too broad)

**Storage reserve**:
Filesystem space Loomarr preserves for the host and other workloads. Neither automatic nor manual
filler acquisition may consume it.
_Avoid_: Storage allowance, spare space

**Storage reservation**:
A temporary claim against available bytes made before media work begins. It prevents concurrent
jobs from each treating the same remaining capacity as theirs to spend.
_Avoid_: allocation, downloaded size

### Filler geography

**Installation geography**:
The instance-wide viewer location: a home country and an optional Place that constrain automated filler use and supply the default for Channels and Sources without their own geography.
_Avoid_: guide timezone, locale, server location

**Channel geography**:
The country and optional Place whose viewers a Channel is programmed for. It inherits Installation geography; a Channel may pick its own Place but cannot escape a configured Installation country.
_Avoid_: station location, timezone, region

**Source geography**:
The country a registered filler Source asserts it serves. It constrains acquisition before discovery or download; an unknown Source is ineligible once Installation country is configured.
_Avoid_: provider location, uploader location, inferred locale

**Geographic scope**:
Whether a Clip is applicable throughout its country (`national`), only near one Broadcast station (`local`), or is not yet known (`unknown`).
_Avoid_: region, location type, reach

**Place**:
A city or municipality picked from Loomarr's embedded location index, identified by its index id and located by its coordinates. A `local` Clip airs where its Broadcast station's community of license lies within the local radius (`filler.local_radius_km`) of the Place.
_Avoid_: market (retired: a typed local-area name), DMA, timezone, region

**Broadcast station**:
An over-the-air TV station from the shipped station directory (#2059), identified by its FCC facility and located at its community of license. Station material recorded off one is local to it. It is never a Loomarr Channel.
_Avoid_: station (alone; it means a Channel's own idents elsewhere), affiliate, network

**Call sign**:
The base letters a Broadcast station held for a dated span (WOR until 1987, then WWOR), without licensing suffixes such as -TV. One station holds a call sign at a time; where the directory still shows two at once, a clip naming it resolves to no station rather than a guess.
_Avoid_: callsign handle, station name, branding

### People and access

**The allowlist**:
The `users` table. You can sign in iff you have a row — a credential proves *who you are*, the
row decides *whether you may enter* (§11). The central authorization invariant.
_Avoid_: whitelist, user list, ACL

**Credential path**:
A way of proving identity: local password, imported media-server account, or SSO. All three
resolve to the same allowlist and none of them provisions a row (§11).
_Avoid_: auth method, provider, login type

**Imported**:
A media-server account an admin explicitly added to the allowlist. Signing in is never
self-provisioning (§11).
_Avoid_: synced, linked, connected

**Contact address**:
An optional destination attached to a person for account messages. It has its own verification
and provenance; it is never a username, credential, or reason to admit someone (§11).
_Avoid_: login email, account email, identity

**Invitation**:
An administrator's durable decision to reserve one local or imported identity and admit it with a
specific Loomarr role after explicit redemption (§11). It is not the link that carries that decision.
_Avoid_: invite link, registration, user

**Invitation grant**:
One expiring, single-use bearer capability for redeeming an Invitation. Only its hash is durable;
email, copied-link, and QR presentation are ways a grant may reach a person (§11).
_Avoid_: invitation, token (too broad), device code

**Notification intent**:
A durable, channel-neutral request for Loomarr to tell one recipient about a typed domain event,
such as an account Invitation or local-password recovery (§11).
_Avoid_: email, message, job

**Delivery means**:
One configured way to execute a Notification intent. Email is the first means; later means do not
change the callers that create intents (§11).
_Avoid_: provider, notification type, channel (already a television Channel)

**Delivery attempt**:
One bounded execution of a Notification intent through one Delivery means, with a safe outcome and
retry classification but no credential or bearer URL (§11).
_Avoid_: notification, send, retry

**Sharing affordance**:
An immediate, administrator-controlled presentation of an Invitation grant, currently copy or QR.
It is not a Delivery means and creates no claim that Loomarr contacted the recipient (§11).
_Avoid_: notification, delivery, device pairing

### Operations

**Activity**:
A curated, operator-readable historical statement about something Loomarr did. Activity is a
product feed, not a technical diagnostic stream.
_Avoid_: log, event log, audit log

**Diagnostic event**:
One structured technical observation from the Loomarr server or a connected Loomarr client,
retained so an operator or support agent can correlate and investigate behaviour.
_Avoid_: activity, log line, console message

**Process run**:
One bounded lifecycle of an external media process Loomarr owns, such as an ffmpeg playout parent,
programme encoder, HLS remux, preparation, or probe.
_Avoid_: stream, session (both already mean different things)

**Process output**:
The bounded technical text emitted by one Process run and retained for diagnosis; media bytes are
not Process output.
_Avoid_: stream output, console log

**Support bundle**:
A bounded, redacted diagnostic package an administrator deliberately assembles for download and,
in the future, explicit submission for help.
_Avoid_: log dump, crash report

**Startup report**:
The ordered health account for one Loomarr application generation, from configuration through
readiness, including required failures and optional degradation.
_Avoid_: boot log, startup table (the table is one rendering of the report)

**Job**:
A named unit of recurring or long-running work on the job bus, with a cron default and a
settings key. Reports progress over SSE and is cancellable (§18).
_Avoid_: task, cron, worker

**Phase**:
One numbered step of the build plan (§21). Its status and gate evidence live in `PROGRESS.md`,
never in an issue.
_Avoid_: milestone, sprint, epic

**Gate**:
The set of tests that must pass for a Phase to count as done. Never stubbed, skipped, or
weakened (AGENTS.md prime directive #2).
_Avoid_: check, CI (CI is where gates run, not what they are)
