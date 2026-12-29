# Filler

Formerly `design.md` §10: the catalog, sources, automatic fetching, storage, pulls, the clip
lifecycle, the media gates, media roles, conditioning evidence and acquisition runs. The per-clip
pipeline is in [filler-pipeline](filler-pipeline.md), compilation structure is in
[filler-structure](filler-structure.md), and tagging, screening and readiness evidence are in
[filler-classification](filler-classification.md). Break and pod policy is in
[scheduling](scheduling.md#breaks-and-pods).

Commercials, bumpers and station IDs are core to "feels like real TV". They are not titles and are
not in TMDB, so filler has its own sourcing pipeline and its own matching, separate from the
provisioning loop (decision [0006](decisions/0006-filler-is-its-own-pipeline.md)).

## Ownership and folders

- **Filler is Loomarr-owned.** Clips live in Loomarr's clip folder, identified by content hash, and
  programme content stays separate. A folder of the household library may be one **source**
  Loomarr copies from (#2151 decision 36: it used to name a media-server library); it is never the
  catalog's only route, never played in place, never modified, and never
  offered to the suggester as programme material. An install with no media server, or with one
  that is down, still gets a full catalog from folders and remotes. "No media server, no
  commercials" must not come back.
- **Ingest runs in the core.** It is an ordinary job on the job bus (SSE progress, cancellable).
  `yt-dlp` and `ffmpeg` ship in the one image. The `FeatureIngest` gate resolves from the binaries
  being runnable, so a broken vendored binary degrades honestly (409 and the Filler empty state).
- **Tunarr-backed channels** read a nullable `tunarr_program_id` filled by the idempotent Tunarr
  `local` media-source sync; internal playout reads `path`. One catalog serves both, and an install
  with no Tunarr leaves the column empty. The sync finds a clip's program by its file name, which is
  what Tunarr titles it by, never by the name the clip shows.

**Two folders, one intake.** `filler.watch_dir` (default `<clip folder>/_watch`) is where clips
arrive, from downloads or by hand, and Loomarr drains it. `filler.dir` is the clip folder: every
clip lives at `a3/f9/<hash>.<ext>` with `<hash>.info.json` beside it. Every source takes the same
route:

1. arrive in the watch folder;
2. hash the file (the sparse content hash below);
3. move it into the clip folder as `<hash>.<ext>`; if the same bytes are already there, discard the
   duplicate;
4. write the sidecar;
5. catalogue the clip.

- The original filename is saved in the sidecar as `originalName` **before** the rename, because
  the filename is a grounding signal for era and brand. The tagger reads it from the sidecar.
- Loomarr rearranges only its own clip folder. The watch folder is drained (moved, not copied, so
  it never becomes a second copy of the library) and nothing outside the two folders is touched.
- **The 15-minute sync does not probe unchanged files.** A per-process probe cache keeps what
  ffprobe reported for each file with the file's size and modification time; a file with both
  unchanged is not probed again, and one that changed, or whose probe failed, is. The content hash
  and the sidecar are still read every scan. After a restart the first scan probes every file once.
- A clip that fails to encode at air time three airings in a row is rejected as `unplayable` and
  taken out of rotation (`Pipeline.RejectAirFault`); its fetched files go with the other rejects
  after a week, and a clip added by hand is never deleted.
- An arrival whose clip Loomarr has let go is taken back as one added by hand
  ([below](#filler-lets-go-on-its-own)).
- A completed download runs the ordinary catalog sync and nudges the pipeline before its terminal
  success event, so new held clips are already in Incoming. A sync failure is an ingest failure.
- **The two paths are one layout, applied per application generation.** Changing either persists
  the desired layout and is restart-required. Changing it moves no data. A missing root may be
  created; a scan failure never becomes an empty scan that prunes the catalog; an unverifiable
  watch/clip aliasing check fails the generation closed. Tunarr registration uses the operator's
  shared-volume spelling of the root; local traversal uses the resolved one, and folder sources
  that alias, contain or sit inside the clip root are skipped.

## Clip identity

A clip is identified by a hash of its bytes; its path is where it lives (decision
[0016](decisions/0016-clip-identity-is-a-content-hash.md)).

- **`id` is a sparse content hash:** the first 64 KB, the last 64 KB and the file size. The API's
  wire identity is the hash too (`ClipDTO.hash`; byte routes take `{hash}` and resolve the path
  server-side), so a path never crosses the wire.
- **Duplicates are catalogued once**, first scan wins. Deleting the winning copy lets the survivor
  return with the same id and its tags intact.
- **A sparse hash is a heuristic.** Two files that share size, head and tail but differ in the
  middle shadow each other. That is tolerable for a synced cache, and it is documented rather than
  silent. Conditioning and reuse boundaries compare full byte streams (below), and so does anything
  that would delete a file as a copy of a filed clip (#5135). A file that only shares the filed
  clip's hash stays where it is, is not catalogued, and the log says why.
- **A file changed outside Loomarr is a new clip.** A transform Loomarr performs inside the
  pipeline files the new bytes at their own hash and atomically re-keys the row, tags, pipeline
  state and lineage. The old hash never names bytes it no longer identifies.
- **A re-key accounts for every column that names a clip** (#2121). Each one is listed with what
  the re-key does to it. Screening verdicts, enrichment, research, cost ledgers and the Ready
  event judge the content, so they move: a Ready clip re-encoded from its master keeps its
  history. Fingerprints and the defect record measured the old bytes, so they are dropped and
  measured again. A clip re-encoded while it airs brings a record measured on its new bytes into
  the same transaction ([the library re-encode](filler-pipeline.md#the-library-re-encode)). The
  identities of a copy that lost a merge stay, so intake keeps skipping them. A schema test fails
  on a `clip_hash` column the list does not name. The web-research attempts are the one reference
  with a real foreign key, which has no `ON UPDATE`, so they step out of the table while the row
  is re-keyed and come back under the new hash in the same transaction.
- **Legacy hash-named files repair themselves at sync.** A file whose stem is an old
  machine-generated hash but whose bytes hash differently is refiled at its canonical path without
  overwriting, and a hash-shaped display name is replaced from the durable catalog name, then from
  grounded facts, then with a neutral "Untitled commercial". Operator filenames are never
  "repaired".
- **An identity change drops the catalog** with a forward-only migration (`00033` did this), since
  filler is a synced cache. Sidecars restore tags; play counts and pins do not survive, and the app
  says so.

**Creative identity: one copy of each ad (#2033).** The byte hash says two files are the same
bytes. It cannot say they are the same advert. `internal/media/creative` answers that from a
fingerprint of picture and sound (`creative-v1-video4fps-gray9x8-audio8k-hk15`): a 64-bit
difference hash per video frame at 4 fps, and a 15-bit band-energy hash per 64 ms of 8 kHz mono
audio, which a gain change does not move.

- **Same** means a duration gap of at most 2.5 s, at least 85% of aligned, informative frames within
  20 bits at some offset within ±1.5 s (mean at most 12), and an audio bit-error rate of at most
  0.30 when both clips have sound. A re-encode, a resize, a trimmed head or tail and a silent copy
  are the same ad.
- **Variant** means not the same, but at least half the frames of a shorter clip (at least 5 s)
  appear in the longer one within 16 bits. A cut-down, an alternate ending, and the same picture
  under another voiceover are variants.
- Solid frames (fades, slates) are ignored. Too little evidence (fewer than 8 frames or 32 audio
  hops) is never a match.
- The hourly `filler-identity` job (`job.filler_identity.schedule`) fingerprints published clips
  it has not measured and caches each fingerprint by algorithm. It also groups the copies of each
  ad and keeps the best copy: higher resolution first, then the copy needing less air-time loudness
  correction (within 1 dB is a tie), then the longer edit, then the earlier arrival. #2034 adds
  measured defects ahead of these. Ahead of them all, a copy added by hand beats a fetched one (#5135),
  since the losing copy is deleted and a clip added by hand never is for one Loomarr found (decision
  15 of #3838). A copy whose row names a download counts as fetched, so a piece cut from a fetched reel
  does too. So does one whose sidecar names a download the database does not hold; naming one it does
  hold changes nothing, since Loomarr then fetched the same bytes after somebody had added them. A
  hand-added copy the [defect floor](#the-defect-floor-2034) refuses loses that lead. Until the floor
  has passed the hand-added copy, or while its sidecar or that download cannot be read, no copy is
  merged into it: it may yet be retired, and the ad would go with it. A copy merges only into a
  survivor it matches directly. Same tolerates a few seconds of difference, so a chain of matches is
  not one ad.
- **A transform that files new bytes** (transcode, conditioning) carries the ad's airings, variant
  links and the copies that lost to it onto the new hash, in the same transaction as the re-key.
- **Merging an inferior copy is one transaction.** The survivor gains its play count, later
  last-played time and airings, inherits a curated name when its own is machine-derived, and takes
  over its pins, exclusions and variant links. The inferior hash and its source hash are recorded
  (`filler_inferior_copies`), so sync and intake skip those bytes instead of importing them again.
  The inferior copy's files stay where they are for a day, then
  [upkeep takes them](#filler-lets-go-on-its-own).
  The same bytes dropped again into a watched folder are left there, never imported or deleted.
  Nothing merges while the survivor's file is missing, when the inferior copy is the only one, or
  while either file has been replaced since the last sync (#5135).
- **Variants stay separate clips, linked** (`filler_clip_variants`). A break never carries two
  versions of one ad, and an airing of any version rests them all in household rotation.
- Split dedup uses the same `Same` verdict, so a reel's repeated spot is discarded by the same rule.

**A clip's name records where it came from** (`name_source`, #1988). The scan takes the
source's info-JSON `title` (`sidecar`), else the sidecar's derived `displayName` with its
`nameProvenance` (`grounded` from evidence, or a split segment's chapter title `source` or
operator edit `curated`), else `originalName` or the bare filename stem (`filename`). Viewer
surfaces never show a `filename` name, however it reads. Migration 00134 backfilled only what SQL
could prove and left the rest `unknown`. The next scan relabels every clip it finds. A segment cut
before #1988 stays `unknown`, because its sidecar never said where its name came from.
An admin may rename a clip (`name` on `PATCH /v1/filler/tags`, #1990): the name is trimmed,
1–120 characters, recorded as `curated`, and written to the sidecar's `displayName` with
`nameProvenance: curated`, which the scan prefers even over the info-JSON `title`.

**Sidecars carry metadata with the clip.** Loomarr writes era, audience, category, kind, the
diagnostic score, `originalName` and the derived name with its provenance into the existing
yt-dlp-style `*.info.json`, so tagging survives a database reset or a move. Loomarr may create or update only `*.info.json` in the media
folders; media files stay byte-for-byte untouched. JSON rather than `.nfo`: nothing consumes `.nfo`
here, and its schema has no place for these fields. The sidecar's `"fetchedBy": "loomarr"` is
portable provenance, never admission authority.

**Download manifests are the quarantine authority (V65).** Archive and yt-dlp publish through one
manifest boundary. Per output it records acquisition and source identity, provider, remote item
id, source URL, media and sidecar paths, byte length, full SHA-256, completion time and state, and
the application persists it before the file is eligible for intake.

- Bytes stay in run-owned hidden staging until the manifest is durable. Publication records the
  intended watch path before the rename, so recovery can tell "not published", "published but not
  acknowledged" and "consumed".
- A row matches by exact path and digest; a symlink, escape, size or digest substitution is a held
  repair, never a match. After intake the row binds the clip hash.
- If durable acquisition state claims the bytes, the clip is held. A missing or damaged sidecar
  cannot weaken that; unprovable bytes stay quarantined with a repair reason and are never deleted
  for it. Once Loomarr has let the clip go and moved its files, every manifest that delivered it
  records `files_gone_at` and claims no file any more: the bytes it named are gone. The mark is on the
  manifest because a clip's row can be replaced or pruned. A manifest whose own file is still outside
  the clip folder, on its way in or held for repair, has delivered nothing and is not marked.
- Operator drops keep their own policy: intake never claims unmanifested files, and a copied
  third-party sidecar cannot create a manifest.
- Provider deduplication advances only after the manifests are durable. Startup recovery is
  idempotent, counts each manifest once, and keeps repair counts visible after newer runs.
- A consumed manifest is the acquisition planner's `already_catalogued` mark; staged, published
  and repair manifests are `already_queued`.

## The catalog

Each clip carries the metadata that lets the scheduler place it:

- `role`: `unclassified`, `commercial`, `bumper`, `station_id`, `psa`, `trailer`,
  `interstitial`, `political` or `news` (the column, the Go field and the wire all say `role`
  since #2323). `unclassified` means no exact role is established; it is
  descriptive, not a lifecycle state, and an unknown filename defaults to it, never to `commercial`.
  A clip whose role, era or audience is unknown fits no channel and never airs (#3838 decision 6;
  `scheduling.md` "Breaks and pods"). Country is judged by the geography boundary.
- **Political ads and news are opt-in** (#2037). `political` is a campaign or issue ad; `news` is a
  news or weather segment, whose format tag sits under `interstitial`. Both download and pass the
  defect floor like any clip, so opting in is instant, but a channel that chose no roles (its policy's
  `filler.roles`) airs every role except these two, and only a channel that names one airs it. A station's own news is the
  exception: it is station material, so it airs wherever that station's idents air, and only within
  the channel's radius. The coverage answer carries the default set, so the channel page shows it
  ticked without a copy of the rule. Migration 00173 renamed the stored `filler.kinds` key and the
  enrichment axis `kind` to `role` (#2323).
- Sources file campaign ads and weather reports as commercials. The free pass reads the item's
  wording (sponsor and stand-by-your-ad disclaimers, ballot asks, news and weather segment names) and
  that answer replaces a generic `commercial` or `interstitial`, never a specific role such as a PSA.
  Its rules are scored on a committed labelled corpus (`kind-corpus-v1`): neither may make a false
  call. Within the generic and opt-in roles a newer accepted answer replaces an older one, so a
  corrected rule takes back a wrong label. The text model knows the two roles but only answers a
  role no source or rule recorded, and its precision is not measured; a campaign ad whose wording
  names no sponsor or office stays a commercial until an operator marks it.
- `era` (decade or year), `audience` (`kids`, `family`, `general`, `late_night`), `category`,
  and `brand` (free text, grounded).
- `duration` from Loomarr's own `ffprobe` scan, `rating`, `source`, and a persisted `transcript`.

**Tags come from a grounding ladder**, cheapest and most trusted first, each tier running only
where the ones above left a gap. A tag is a fact only when its signal literally contains it.

| Tier | Signal | Cost | Catches |
| --- | --- | --- | --- |
| 0 | filename or folder convention | free | eras and kinds encoded in names |
| 1 | source sidecar text (title, description, uploader) | free | clips that describe themselves |
| 2 | LLM over the text signals, giving era, audience, category and brand | cheap | text-described adverts |
| 3 | Whisper transcript, fed into tier 2 | moderate | adverts that speak their brand |
| 4 | frame heuristics (black-and-white, aspect ratio) | free | era hints without usable text |
| 5 | vision LLM over keyframes | expensive | silent adverts and on-screen logos |

- **Era is relaxed, because it is flavour rather than safety** (#3838 decision 7). A year that
  appears literally in the filename, sidecar text, transcript or on screen grounds the era. With no
  literal year, the vision model's decade estimate from picture and sound is kept when it reports
  high confidence and the clip has no era: it is stored as the decade's first year (1990), as
  inference-ranked evidence (`frame.era_estimate`), so item metadata, the operator or any literal
  source replaces it. A low-confidence estimate and a frame-heuristic hint stay an uncited Context
  suggestion, shown as "Likely" until the operator sets the era (`PATCH /v1/filler/tags`).
- **Audience is strict for kids** (#3838 decision 7). An audience stands as a rule match, an
  operator, a listing or a source default (non-inference evidence on the axis), or as one model's
  answer plus a non-inference cue that agrees. One model's answer alone is a guess: every channel
  but a kids channel takes it, and a kids channel airs a kids or family clip only when it is backed.
  A guess that a late-night cue contradicts reads as late-night.
- **A write names what it changes.** `PATCH /v1/filler/tags` writes `era` and `audience` only when
  the body carries them: omitted leaves the stored value and its evidence alone, an explicit `0` or
  empty string clears. The same holds for the bulk retag.
- **A frame read yields to stronger evidence.** The vision pass writes `era` and `brand` only while
  the axis holds no item-metadata or operator evidence; the rest of the pass (visible text,
  taxonomy) always lands. An operator who clears an era keeps that choice: the cleared axis holds
  operator evidence, so no later frame read dates the clip again.
- **Transcription is selective:** only when the source description is thin or a text-only pass
  left the clip unidentified. It is local by default; a connected service is an explicit opt-in.
  Transcripts persist to the store and the sidecar.
- **Vision** uses a separate `AskAboutImages` call (hosted `image_url` parts) and Ollama's
  per-message `images` locally. Keyframes come from `ffmpeg` stills. Vision JSON is field-tolerant
  and evidence-strict: a wrong-typed optional field is dropped without discarding the rest, a
  numeric-string era is accepted, and invalid JSON is a retryable provider failure. Ollama vision
  requests use native JSON mode.

**Removing a clip is a tombstone.** **Remove from catalog** marks the row removed; it deletes
neither the row (the next scan would re-create it) nor the file. The scan's upsert may not clear
the mark. Removed clips are excluded from the listing and pod assembly by default, so no caller
has to remember a flag. Restoring clears the timestamp.

## Sources

Every source is one row in one list (decision [0014](decisions/0014-sources-are-one-flat-list.md)):
kinds `folder`, `library`, `archive` and `youtube`. Each kind declares whether it is searchable,
fetchable and operator-removable.

- **Uniqueness is on the target**: one row per distinct path or library id. Any number of folders
  and libraries may be added. `filler.dir` is the first folder and the default download target, not
  the only one scanned.
- **"Not configured" stays expressible.** The config-backed seed rows are present even when unset,
  with a blank target and a `not configured` badge, because that answers "why is my catalog empty?".
- **A fresh install seeds sources but downloads nothing.** Three Archive.org collections seed with
  targets verified against the live API (`classic_tv_commercials`, `vhscommercials`, `tv_ads`),
  each with a human-readable label. The `youtube` row seeds empty, a prompt to bring your own
  channel or playlist. `packs` is not a kind until a real pack index exists.
- **Curated sources** (#2035, decision
  [0045](decisions/0045-loomarr-recommends-curated-youtube-channels.md)).
  `internal/filler/curated/sources.json` is a versioned list of vetted archive.org collections and
  YouTube channels, each with a label, era range, region and notes.
  - **Offered once, switched off.** Each boot offers the entries this install has not been offered
    (`filler_curated_offers`), as sources switched off. Loomarr switches one on only with a consent:
    the two below, or the operator's own hand. Both are worked out before each fetch pass, and a
    source neither wants any more is switched back off.
  - **For a nearby station** (#2059 decision 10; #2066). An entry may list the broadcast stations
    whose material it mostly holds (`stations`, station ids), stored on its offer and refreshed by
    every list version. Setting a place is the consent for its local sources: an entry covering a
    station within the radius of the installation's or a channel's place is wanted. Coverage only
    chooses where to look: each clip's locality is still decided on arrival.
  - **For the channels** (#5142, decision
    [0053](decisions/0053-one-switch-lets-loomarr-choose-sources.md)). `filler.source.automatic` is
    the household's consent, off by default. While it is on, an entry is wanted when some channel,
    paused ones included, airs ads of the entry's years from its country, and the household fetches
    from that country. Years or a country the entry doesn't state rule nothing out. What the ad sets
    are short of doesn't move the switch; it decides what each check takes.
  - **The operator's switch wins.** `switch_reason` on the offer says why it is as it is: `place`,
    `channels` or `operator`. A curated source the operator switches either way, deletes, or had
    added by hand is theirs, and Loomarr leaves it alone. Sources marks the others "For your area" or
    "For your channels".
  - **Operator rows are never overwritten.** A source the operator already added by hand keeps its
    label, switch and geography, since the curated id is the one adding it by hand would give. One
    they deleted is not offered again.
  - **Checked weekly.** The `curated-sources` workflow (`scripts/check-curated-sources.sh`) checks
    each entry weekly, and on any change to the list. An archive.org entry must still be a
    collection with items; a YouTube entry must list at least one video through the yt-dlp
    version the image pins. A removed or renamed entry fails the job. On an install, a dead source
    is reported by the ordinary source-health checks.
- **A disabled source is not scanned, fetched or searched, and cannot enter a pull**, re-checked at
  approval. Its clips stay. The switch is enforced at the scan and fetch sites, not by dimming a
  row. It does not bind an admin's deliberate one-item actions (global discover search, a typed
  `POST /v1/filler/ingest` URL).
- **Providers have master switches** (`filler_providers`, keyed by `kind`). The source projection
  owns `effectiveEnabled = provider.enabled && source.enabled`; pausing a provider keeps each
  child's saved switch and blocks enumeration, search, fetch, pull proposal, approval and
  registration of new targets. The read model shows both values ("Paused with Archive.org").
- **Grouping is derived from `kind`**; there is no `parent_id`. The wire is a flat pre-ordered
  array with `group` and `parentId`. Fetch overrides apply only to leaves, and a provider's
  `lastCheckedAt` is a read-only maximum over its children. `folder` and `library` do not group.
- **Licence metadata is passive provenance.** It is recorded when the provider supplies it; absence
  means "not provided", never public domain. It never ranks, filters, holds, rejects or admits, and
  it stays off the Sources UI.
- **Region preference** (#2035). `filler.region_fallback` is an ordered list of countries after
  `filler.home_country`, for example `GB, CA, AU`. A listed country's **national** commercials
  pass the hard geography boundary and its country-wide sources may fetch; its local ones, and
  every unlisted country's, never do.
  - Within a ladder rung the home country's clips rank first, then each listed country's in
    order. Region yields to era: a GB ad from the channel's own era outranks a US ad from a
    widened one, which is what "when US supply for an era runs thin" means.
  - An unattended pass asks home sources first, then each listed country's.
  - A channel inherits the list, a channel in another country too (#2030 decision 16), less that
    channel's own country. A language no channel uses is still rejected by the language check.
  - The list is edited under Filler › Settings › Automatic downloads.
- **Local means near a broadcast station** (#2059 decisions 2, 7, 8; #2062). The Installation picks
  a place from the embedded location index (`filler.home_place`, an index id; the country stays
  `filler.home_country`), and `filler.local_radius_km` (default 100) sets how far its stations
  reach. A Channel may pick its own place; without one it inherits the Installation's, but only
  in the Installation's country, so a channel set to another country airs no local clips until it
  names a place there. A `local` clip is eligible only when its broadcast station's community of license is within
  the radius of the effective place, so a station with no place, a clip with no station and a place
  outside the country all fail closed. A `national` clip needs only the country. There is no typed
  market anywhere: the free-text `filler.home_market`, channel market, source market and clip
  market are gone, because a name like "New York" could not be matched against a station.
- **A clip no current place can air is removed** (#2059 decision 14; #2064). After each
  enrichment and research pass, a clip whose geography is settled is checked against every current
  place: the Installation's area and each Channel's. It is removed when none can air it: a `local`
  clip whose station is outside every place's radius, or a `national` clip from another country.
  "Settled" means a `national` or `local` answer on evidence stronger than an inference; unknown or
  inferred geography is never a reason to remove a clip. Removal is the ordinary catalog tombstone,
  so the clip's hash stays known and fetching never pulls it again. Nothing restores it when a place
  changes later.
- **A break holds at most one station segment, last** (#2059 decision 12; #2065). A station
  segment is a `local` clip that is not a commercial: the station's news, weather, ID or promo. Once
  a break has one, no other is picked, and it moves to the end of the break body so it airs right
  before the return bumper (or is that bumper). It never opens a break. Local clips have no quota,
  and a local advertiser's commercial is an ordinary ad. Spacing and household rotation apply as
  to any clip.
- **Geography is inherited.** A source without explicit coverage uses the Installation geography,
  live. An explicit country is an Advanced override. The read model reports the
  effective geography, whether it is inherited, and one readiness state (`ready`, `off`,
  `needs_location`, `not_configured`, `out_of_area`). Candidate geography stays a hard acquisition
  constraint, and Installation or inherited geography is never copied into a clip's location:
  inheritance answers "may we fetch from it", never "where did its clips air". Only a country the
  source itself declares is clip evidence (`registered_source:<id>`). An undeclared source
  contributes nothing, so its clips stay unknown and a household country excludes them (#1670:
  British archive ads aired as "US" when enrichment copied the inheritance).
- **The broadcast station directory is shipped data in the database** (#2059, #2060). Every US
  full-power and Class A TV station (`broadcast_stations`) has its community of license and the
  dated base call signs it held (`broadcast_station_call_signs`; WOR 1949-1987 then WWOR). It is the
  only source of a station's location: "local" means a station within the household's radius, and
  a call sign from any evidence step must resolve here or it carries no location. `cmd/station-data`
  builds it from the frozen FCC CDBS files plus a committed Wikidata snapshot for history CDBS never
  recorded (Cleveland's KYW 1956-1965). Its rules: CDBS's first row opens a tenure rather than
  dating it; a later row dated earlier corrects the rows it predates; an open start ends where
  another station's dated tenure of the same call sign ended; a full-power station keeps a call
  sign it shares with a Class A one (WWNY-TV over WWNY-CD); a Wikidata item without an FCC id joins
  the one FCC station holding its call signs over the same years. Pairs still shown holding a call
  sign at once are counted by the generator and resolve to no station. Boot applies the newest
  unapplied seed revision by replacing every row; nothing else writes it. Canada and call-sign
  changes after October 2023 are known gaps.
- **Attribution gap.** The folder scan writes `Source = "filler-dir"` for every clip and the
  sidecar does not record which remote source fetched it, so per-source clip counts are sums of
  what children claim. Per-source attribution is an intake change, tracked separately.

**Finding a source is not adding it (V67).** A search hit is a transient provider result;
resolution verifies typed input and returns one canonical target; only `POST /v1/filler/sources`
registers. Search hits and resolutions create no row, download nothing and grant no authority.

- One provider-neutral finder owns the contract. Archive.org searches `mediatype:collection` and
  resolves through `/metadata/{id}`, refusing non-collections. YouTube uses yt-dlp in flat,
  listing-only mode, collapses hits by channel and resolves to `/channel/{id}/videos`; a video-only
  URL is refused as a source. Both fail closed when the provider is paused.
- Resolution returns at most three example items. They stay text-only until the operator asks for
  the provider's own player; **Open original** is always available. Archive examples are video
  items ordered by download count, which does not change what acquisition may inspect.

**The Sources page.** *Your files* comes first, then one section per provider with its master
switch and one search-or-paste finder. Registration is an explicit action after the exact target
is shown; **Cancel** discards the selection and a late response cannot restore it. Turning a
provider off folds its body closed without changing child switches. A registered row shows its
switch, name, one status and one way into the source workspace.

- The workspace is the application Sheet at `/filler/sources/{sourceId}`; direct links, reload and
  Back/Forward restore it, and a stale id returns to the index. It holds the check outcome,
  provider link, the three-item preview, the clip browser, the location exception, cadence and
  limits, and removal. A target is shown read-only; re-pointing is remove and re-add.
- **Look for new clips** is the manual action (see fetching below). Archive's **Find a specific
  clip** starts collapsed; its **Queue download** keeps the parent source and item identity and
  moves through Queueing, Downloading, then **Added — being checked** or **Couldn't add**, with the
  acquisition GET authoritative after reconnect.
- Row counts separate ready clips from the Incoming conveyor ("0 ready · 12 being checked"), using
  Incoming's definition. Disabled rows are greyed. At ten sources a section adds a filter; without
  one it shows every problem row first and five healthy rows behind **Show N more**.
- The page header pill reads sources on, clip count and last scan time. There are no Sync or AI-tag
  header buttons; the Tasks page runs any scheduled job now.

## Automatic fetching

An enabled source is checked on its effective policy and new items download without anyone asking
(decision [0015](decisions/0015-sources-fetch-on-their-own.md)).

- `filler.fetch.every` is the only user-facing cadence. A per-minute internal planner makes no
  provider request unless a source is due by its durable `last_checked_at`. A successful listing
  records the check even when it finds nothing. Failed listings back off 1, 5 and 15 minutes, then
  hourly, and success clears the backoff. The row projects its next eligible check.
- The planner leases a source for at most 30 minutes before a provider request, so a scheduled
  pass and **Look for new clips** cannot enumerate it twice, and a stale worker cannot complete a
  newer claim.
- **Per-source overrides** of interval and count are nullable, and NULL means inherit (`0` already
  means "never"). Advanced source settings offer: use the defaults, use a different schedule, or
  never download automatically. Reset clears both overrides. Filler → Manage presents the global
  policy as **Automatic downloads** (Never, 6 h, 12 h, daily, weekly, custom) and states the
  consequence ("3 sources means at most 30 new clips per check").
- **Fetching fills each ad set's recipe and stops when none is short or worn** (#2035, #5142, #5154;
  decisions 1 and 16 of #3838). An **ad set** is the clips that the channels of one decade, audience, place and
  language share, so a hundred channels of ten kinds need ten sets. Channels narrowed to different
  roles or categories do not share one. A clip counts toward every set that can air it from its own
  era.
  - **Size.** A set is sized for the household's longest viewing evening with no repeat, by the
    channel that asks the most of it. An evening is a run of watched airings (rotation's history,
    #2017) with no silence over two hours, across every channel, since an ad rests household-wide.
    Each decade takes the most airings any evening of the last eight weeks drew from it.
  - **A channel spanning several decades** draws on each decade's set in proportion to its lineup's
    release years, evenly when none is known, and not at all on a decade it plays nothing from. Its
    airings are shared between the sets the same way.
  - No channel takes fewer than the rotation-spacing minimum from its sets together: the household's
    `filler.cooldown_seconds` at about 13 ads an hour, 54 at the default 4 h. A per-channel
    `commercialSpacing` does not raise it.
  - Until the household has four weeks of history, every channel is sized for a default six-hour
    evening, about 80 clips. After that, a decade nobody watched adds nothing of its own.
  - **Recipe.** Of each 80 clips, 65 are commercials and 15 are other break material:
    public-service spots, promos and short interstitials. Each line is sought on its own, so more
    commercials never stand in for the 15. A line the channels' roles do not admit gives its share
    to the other.
  - **What counts.** A product category counts for at most a fifth of the set and a brand for at
    most two clips, so more of the same ad leaves the set short. An unknown category or brand is held
    to neither, and a channel narrowed to chosen categories has no category limit. Versions of one ad
    count once. A holiday clip never counts, since the set would be short again after the holiday, and
    nor does a network's own piece (decision 0050), since channels on several networks share the set.
  - **Bookends** are counted for each channel: at least 6 bumpers or station IDs its audience
    ceiling admits.
  - **An ad wears out** (#5154, decisions 2 and 25 of #3838). One the household has watched 5 times,
    on any channel, is worn: 10 times when `filler.freshness` is slow, 3 when it is fast. A set counts
    its worn ads last, after everything fresher, and seeks a replacement for each one it still counts.
    So a worn ad keeps its place until a fresh one of its kind is Ready, and with nothing new to be had
    the set airs what it holds. [Upkeep](#filler-lets-go-on-its-own) then lets the worn one go. The
    count is `clips.play_count`, since `filler_airings` keeps only a clip's newest airings, less the
    plays an ad that returned had before it was let go.
    - **On a Tunarr channel an ad wears out by its time on the channel's list** (decision 26 of #3838),
      since Loomarr cannot see what airs there: 4 weeks, 8 when `filler.freshness` is slow, 17 days when
      it is fast. Whichever comes first, the airings or the time, makes it worn everywhere. The hourly
      upkeep pass adds the time since its last pass to every clip on some channel's list, as Tunarr
      reports the lists (`listed_seconds` on the pipeline row). Two passes more than two days apart add
      nothing. An ad that leaves a list and comes back goes on from the time it had; one that was let go
      and downloaded again starts from none.
    - An ad any channel pins never wears out, nor does one added by hand, so they count like any fresh
      ad. Bookends don't either: a channel airs its few in every break, and an ident is part of its
      look. Nor do holiday clips, which are in no set.
    - An arrival can leave the worn ads where they are: a listing with no year turns out to be of
      another decade, the clip is refused or merged with a copy the library holds, or it is one more ad
      of a category the set has its fifth of.
      Each such download of the past week holds off one replacement its listing says it might have
      been, or more of them would be fetched at every check. It is counted by its gap key, as clips on
      their way are. The pieces of a cut reel count one by one, except a piece merged with a copy the
      library holds, which holds off nothing. What a set is short of is never held off.
    - On a disk with no room for whole sets nothing turns over: every ad counts, worn or not, and there
      is no room for a fresh one beside it. No set gives up an ad before its replacement is Ready.
  - **Clips on their way count** until they are Ready or dropped: what a queued run has still to
    download, a download waiting for intake (a day at most, since intake leaves some files in place),
    and a clip in the pipeline. Each is recorded with a gap key: the role and years its listing states
    (`era:1994` or `era:1990-1999` for a commercial, `role:psa:1994`, `role:bumper`,
    `role:local_news:1994` for news a station search found), or `station:<CALL>` for a station
    search's hit that states no role. It counts for every set short of
    that role whose era holds all those years. One that no era holds, or whose years are not known,
    counts once, for the largest need it may fill, and a station's for the largest that is left. Of
    sets for different countries or languages it counts only toward the place that lacks the most,
    since a clip is for one place and the key doesn't say which. A clip waiting on a person does not count.
  - **What a listing states** is read before download (`listing.Read`), with the rules enrichment
    applies on arrival, so an item is chosen as what it will be filed as. A word that only might state
    a fact is ignored, since an item wrongly passed over waits for a need it doesn't fit.
    - **Role**, from the title, then the description. A title that names no role is an interstitial
      when it says promo, continuity, sign-off or new episode, and news when it says newscast. One
      for an episode, a full film or show or a game's coverage is a programme, which no set needs.
    - **Years**, from the title, then a year in the description, then the provider's own year field,
      then a decade in the description. A decade ("1980s") is a range; "60s spot" is a length.
      Years more than ten apart are a history, not a date.
    - **Country**, from a network or broadcaster, or an adjective before what the item is ("Canadian
      commercial"). "Advert" rules out the US and Canada.
    - **Language**, when the title names one as a language ("Spanish commercial", not "Italian
      dressing") or is written in its script.
  - **An unattended pass takes only what a set is short of.** An item counts by those facts against
    the roles the set's channels chose, and its years, countries and language. One of no stated role
    is taken for a commercial; any other fact left unsaid rules nothing out. A nearby station's own
    news, found by its search below, counts for a channel that airs station IDs and has a station near
    its place. An item no short set
    needs is passed over (`not_needed`). The pass still lists as far as an uncapped one. When no set
    is short it asks no source, reports `stoppedBy: target`, and reads the target again after 15
    minutes. **Look for new clips** is held to none of this; there the shortages only rank.
  - **What a check leaves waits** (`filler_source_listings`): the items no set was short of, and
    those past the check's cap. A check moves its source's checkpoint past everything it reads, so
    what it leaves is recorded in the same transaction. Each later check of the source chooses from
    what waits and a set is short of, as well as from the new part of the listing, and an item it
    queues stops waiting. **Look for new clips** takes what a set is known to be short of,
    then what is new, then the rest of what waits except programmes, up to its cap. The listing's text is kept, not what it was read as, so better
    reading rules reach old items. An item the walk left is offered afresh when a station search
    finds it, since that search vouches for it. A source reports how many items it has `waiting`.
  - **A listing does not say everything a set needs.** It rarely states an audience, and an undated
    item can turn out to be of any era, so a set no source can fill keeps taking up to the limits
    below on every pass. More sources that suit the channels, which `filler.source.automatic`
    switches on, make that rarer.
  - To serve this, airings are kept whole for eight weeks (`clips.AiringHistoryAge`), not
    one day; beyond that a clip keeps its newest four.
  - A short pass also **searches each enabled archive.org source for nearby stations** (#2066).
    The search covers the call signs of stations in a place's radius that were held during a short
    channel's era. A pass asks at most four of them, rotating hourly. Hits rank ahead of the
    listing. A hit that states no role may fill any line; one that
    states a role or a year is held to it. A hit only says where to look: each clip's locality is
    still decided on arrival. Nearby call signs never make a target unmet. YouTube sources are
    not searched.
  - **Open search** (#2067) comes after the sources. Only a pass they left short, and only one with
    nearby stations in a short era, searches all of archive.org. It looks for two of those call
    signs a pass, also rotating hourly, and takes no more than the remaining shortfall. A hit is
    from nowhere vetted, so a deterministic listing gate (`acquisition.ListingGate`) reads its title
    before anything is downloaded. The title must:
    - carry no word from the safety list;
    - name no language, and use no script, that no channel airs;
    - give a year, with every year it gives inside a short era;
    - name a station near some current place, under the call sign it held that year.

    The gate asks no model. A hit that passes is acquired under `search:archive`, a source id no
    row has, and then runs the whole pipeline, which decides its locality afresh.
  - **A let-go ad may return** (#5154, decision 2 of #3838), once it has been gone 6 months: 12 when
    `filler.freshness` is slow, 4 when it is fast. A month here is 30 days. This comes last, after
    open search, and only in an unattended pass, so the ads nobody has seen that the sources have
    listed go first. It fills what the sets still lack, less what the enabled sources have waiting for a
    later check. The longest gone return first, within the limits below.
    - A pass in which a source could not be checked brings none back, since that source is asked again
      soon. What a source has yet to list, part-way through its walk, does not hold an ad back.
    - An ad returns from a source that brought it, which must still be checked automatically, or from
      open search. It is matched by the role, year, country and language the library learned. One that
      several sources brought returns from one of them.
    - It must have been on air and all its files must be gone. An ad stays away while any other
      download of the same item, by any source, is on air, held, on its way, rejected or removed. A reel
      does not return, nor does a piece cut from one.
    - An ad some channel leaves out does not return. That choice names the clip's bytes, and the ad may
      come back as others.
    - One let go because no channel could air it returns only if that was for its role, years or
      language, since the sets match on those. A listing would not show the other reasons (its
      facts, length, picture, category, audience, geography, or a channel leaving it out), so it would be
      fetched only to be let go again. A network's own piece (decision 0050) does not return whatever it
      was let go for, since no set counts one.
    - Until its file arrives nothing else says an ad is on its way back, so it is first claimed among
      the [failed downloads](#filler-lets-go-on-its-own), as a retry is. No later check queues it twice,
      and one that fails is retried and then rests like any other. The retry comes at the start of a
      pass, as every retry does. An item its source no longer has, or cannot size, is a failure too.
    - It runs the whole pipeline again, and it wears out again after as many airings as before: the
      plays it had already are kept in `plays_before` on its pipeline row and do not count.

Unattended fetching can fill a disk, so it is bounded by limits that fail toward doing less:

| Bound | Default | Why |
| --- | --- | --- |
| `filler.fetch.every` | `6h` | default interval; `0` stops inheriting sources; custom values run from 1 minute to 7 days |
| `filler.fetch.max_per_run` | `10` | items one source may pull per check, so a huge collection trickles in |
| `filler.fetch.max_catalog_clips` | `2000` | ceiling on the clips on air or held, not those let go or removed; at the limit auto-fetch waits for [clips no channel needs to make way](#a-full-budget-evicts-instead-of-stopping-filler), while manual queueing and approved pulls still work |
| `filler.storage.library_budget_gb` | `0` (automatic) | soft allowance for managed filler media (below) |

`filler.freshness` is no bound, but it sets how many replacements are fetched: an ad wears out after 10
watched airings (`slow`), 5 (`normal`, the default) or 3 (`fast`), or 8 weeks, 4 weeks or 17 days on a
Tunarr channel's list, and may be fetched again 12, 6 or 4 months after it was let go.

- One pass queues at most **50 items per provider**, a fixed internal protection. Sources left due
  are taken next pass, and a provider cannot starve others by restarting from its newest items.
  The catalog and disk ceilings stay global: the operator is protecting one disk.
- **A YouTube channel or playlist is walked from front to back across checks** (#5142), then from the
  front again. A check reads the next 500 places, and the first 30 as well, where a channel lists its
  new uploads; what is new there ranks ahead of the rest. A playlist may add at its end instead, and
  the walk finds those. The checkpoint is the
  last place read. Places move as videos come and go: one read twice is already known, and one that
  slips past is read on the next walk. YouTube is paged only from its front, about a second for each
  hundred places, so a check costs its depth and the walk turns back after place 10,000. A failed
  check does not move the checkpoint.
- **An archive.org collection is walked from newest to oldest across checks** (#5142), then from the
  start again, so every item of a collection of thousands is offered in time. The checkpoint is the
  last item read, by the date it was added and its identifier. Asking for the items after that place,
  rather than for a page number, has no depth limit (archive.org's search stops at 10,000 results)
  and keeps its place while items come and go. A check walks past items it already has, reads at most
  four pages, and stops once it has several times its budget to choose from. While compilations wait,
  pages are small, because each new item's runtime is read; a page there was no time to measure is
  left for the next check. An item whose runtime is unknown even so waits when its title names a reel
  ("commercial breaks"). A walk of thousands of items takes weeks, and an item uploaded meanwhile
  waits for the next one: these are archives of old advertising, where what was added last week is no
  likelier to fill a set than what was added years ago.
- Before download, YouTube entries are rejected when duration is unknown, shorter than
  `filler.min_duration`, longer than `filler.autosplit.max_duration`, or live, upcoming, private,
  unavailable or incomplete. Within what one check reads, titles that differ only by a duration suffix
  prefer the fuller cut; unsuffixed titles never collapse on text. Archive keeps its metadata-tolerant
  behaviour. Each successful check persists a closed summary of outcomes (queued, known, too short,
  too long, live, upcoming, private, unavailable, incomplete).
- **Archive.org and YouTube are peers.** Each registered remote is enumerated by its stored `kind`
  (Archive's bounded collection API; yt-dlp flat-playlist listing) through enumeration and download.
  Listing belongs to the provider (`internal/filler/source`: its window, cursor, duration-cut
  choice, station searches and metadata screen); the fetch pass owns the budget, lease, shared
  rejection, dedupe, selection and queueing. A source whose provider is not registered is inert:
  a scheduled pass skips it, a manual check refuses it, and the row is kept. The folder and the
  library are registered as scanned providers, never fetched. The registry also answers what the
  API and the Sources page need to know about a kind: its label and address hint, how an operator's
  address is read (`Addresser`), how sources are suggested and verified (`Finder`), whether a
  source can be searched in place (`Searcher`), and what is shown under its rows.
  `GET /v1/filler/providers` publishes each registered provider with its capabilities and the
  words the Sources page shows for it (heading blurb, source noun, finder copy and minimum
  query, address label and hint), so a provider added to the registry reaches the client without
  a client change. The web names no provider: provider ids on the wire are plain strings checked
  against the registry, a source row carries its provider's page (`pageUrl`) and each example its
  player (`embedUrl`), and the suggestions route answers an address with the one source it names
  (`exact`) because only the provider (`Recognizer`) can tell an address from words to search for.
  A web test fails on an `"archive"` or `"youtube"` literal in production source.
  URL inference is kept only for a URL an admin typed. Both share the same bounds, governor,
  acquisition record, held lifecycle, sidecar and admission authority.
- **Look for new clips** runs one bounded fetch pass for the selected source and then scans local
  sources. It may run before the source is due or with automatic timing off, but it keeps the
  source and provider switches, geography, deduplication, active claims and every ceiling. The
  response names the source and the result ("Checked Classic TV Commercials — 2 clips queued").

Three properties are not negotiable:

1. Only registered, **enabled** sources are polled.
2. Everything fetched arrives **held** and converges automatically; registration or an explicit
   one-item queue is the household's enrollment authority, and optional classification creates no
   second approval gate.
3. A limit that stops fetching is **reported**. The filler status read measures the live catalog and
   the governor measures the disk, so the warning clears as soon as there is room. A catalog at its
   limit is named only once [no clip can make way](#a-full-budget-evicts-instead-of-stopping-filler),
   which after a restart the next hourly pass finds out.

A bulk backfill of a large collection is a pull's job, where a human approves the plan.

## Storage is reserved before Loomarr writes

One `storagegovernor.Governor` sits before every Loomarr-managed media write. Callers supply a
conservative estimate; the governor owns filesystem identity, capacity, managed usage, in-flight
reservations and the operator-facing decision.

- **Hard free-space reserve:** `clamp(10% of filesystem capacity, 2 GiB, 20 GiB)`.
- **Automatic filler allowance:** what the channels' ad sets need, or `min(10% of capacity, 20 GiB)`
  when they need less, ending 1 GiB short of the hard reserve (decision 13 of #3838). A positive `filler.storage.library_budget_gb` replaces it.
  - The need is the most clips the [sets](#automatic-fetching) and the channels' bookends take, paused
    channels included, at 64 MiB each, the average measured over a household's library. Half as much
    again covers downloads, reels waiting to be cut, and files in quarantine. It is read at start and
    by each hourly `filler-upkeep` pass, so the allowance follows the channels.
  - The holiday ads each channel keeps through the year, up to an evening of each holiday, are in the
    need too (#5163). They are in no set and never make way, so uncounted they would take the sets'
    room. Only the ones on air count, since nothing seeks more.
  - Ending short of the reserve keeps the allowance the limit met first, even on a disk other files
    have mostly filled: eviction makes room under a full allowance and cannot under a full disk. As
    other files take the room the allowance shrinks no further than 1 GiB below what filler holds, so
    they cost the library little more than the room it asks for.
- Availability is the smaller of the remaining allowance and free bytes above the hard reserve, less
  active reservations on that filesystem. A smaller allowance pauses new automatic work and deletes
  nothing itself; a reservation it refuses is then answered by
  [eviction](#a-full-budget-evicts-instead-of-stopping-filler).
- A confirmed manual import may exceed the soft allowance, never the hard reserve. An unknown
  estimate or capacity is never permission to write.
- `Reserve(estimate)` is atomic per filesystem and returns a lease or one pause reason:
  `library_limit`, `host_reserve`, `estimate_unknown`, `capacity_unavailable`. When neither the
  allowance nor the disk has the room, the reason is the tighter of the two. Leases are taken before queueing, revalidated before execution, charged as output grows and released on success,
  cancellation or failure. Writes have a byte ceiling, so a dishonest provider length cannot
  overrun.
- **A pause is never a verdict on the clip** (#2031). A pipeline rung that the governor turns away
  waits on its rung without spending an attempt, records the pause reason on the ladder, and asks
  again later. It never reaches the fatal-rung rule, so lack of room can't reject a clip as
  `unplayable`.
- An acquisition lease covers its staging ceiling, `source + max(source/4, 32 MiB)`. Transcode,
  split and artwork reserve their own peaks when they run. Leases are per item and
  released as each download ends. An unsizable item is planned from its duration and height, else a
  512 MiB cap.
- Reservations group by filesystem, not path. The hard reserve aggregates every domain on the
  device; soft budgets stay per domain. A cross-filesystem move reserves the full copy first.
- **Managed usage is a running total, never walked under the lock.** Each filesystem and domain
  is walked once on first use; leases then add the bytes they report written, and a background
  re-walk every 10 minutes replaces the total to correct drift from writes the governor never saw
  (a released lease's abandoned staging stays counted until then). Reservations and snapshots read
  only the in-memory total and the live capacity probe, so a large library does not slow them.
  Repointing a live managed root discards its total and walks the new tree.
- Restart forgets leases but not bytes. Automatic cleanup removes only cancelled or incomplete
  private staging, superseded temporary output and unreferenced generated artifacts under a
  retention contract; never admitted clips, pinned media, review evidence, source masters, symlinks
  or unknown files. The one exception is a clip let go by [upkeep](#filler-lets-go-on-its-own).

### Filler lets go on its own

Filler is a cache sized to the channels (#3838), so work that failed does not keep its space.
The hourly `filler-upkeep` job (#3855) has fixed numbers. The one choice is `filler.freshness`, which
says how often an ad airs before it makes way (decision 25 of #3838):

- **A clip Loomarr fetched and rejected a week ago is let go.** In one transaction the row is
  re-checked: still rejected for at least 7 days, fetched (it has an acquisition), and pinned by no
  channel. Then the clip is taken off the catalog for good (removed and reaped, as
  `RetireDefectiveCopy` does) and its pipeline row records `files_deleted_at`. The row keeps its
  reason, so "why did this go?" stays answerable, and it is no longer offered for retry or restore.
  A clip added by hand is never let go, and the consumed acquisition still blocks a re-download. A
  piece cut from a reel carries the reel's acquisition, so it is fetched or added by hand as the reel
  was, here and in every rule below (#5136).
- **A clip on air that has fitted no channel for a week is let go** (#5135, decision 4 of #3838). Each
  pass asks how the channels stand toward every clip on air. A fetched, unpinned Ready clip that fits
  none gets `idle_since` and `idle_reason` on its pipeline row, the reason being the one most channels
  give. The first pass that finds a channel able to air it, or finds it off the air, clears both, so
  its week starts over. Runner writes leave them alone and a re-key carries them along. After 7 days
  the clip is retired as an [eviction](#a-full-budget-evicts-instead-of-stopping-filler) is, with the
  same refusals, and the row keeps both as the record of why.
  - What counts as fitting is what eviction counts: a paused channel does, a detached one does not.
    With no channel nothing is idle.
  - **A holiday clip is judged as in its season, whatever the date** (#5154, decision 9 of #3838), so
    it is kept through the off-season. One no channel could air even then is idle for that reason, and
    one for a holiday the household's country does not keep is idle for `season`.
  - **Each channel keeps an evening's commercials for each holiday**: 80, the default six hours',
    the nearest its era first, then the least aired. A channel of several decades keeps each one's part
    of that for ads of its own years, split as its ad sets are and rounded up, and what a decade cannot
    fill goes to the others. The household's
    own evenings do not size it: they are measured over eight weeks, and fetching seeks no holiday
    clips, so one let go after a quiet summer would not be back for its season.
  - **A holiday commercial no channel keeps is idle for `holiday`** and gets the same week. So one that
    has aired often stays until a fresher one takes its place. A clip of two holidays stays while either
    needs it. Pins and bookends are outside the count. Aired counts are `clips.play_count`, since
    `filler_airings` keeps too few old airings to tell last season's apart.
  - A clip in a break inside the guide window waits until it is in none.
  - A failed read lets nothing go. When the channels cannot be read the marks stay as they were too.
    The channels are asked again right before anything goes, so a change made during the pass counts.
  - The week is one somebody watched. `idle_seen` is the last pass that found the clip idle; more than
    two days since then, or a clock that went backwards, starts the week over.
  - Merging copies starts the surviving copy's week over, since a channel may have been airing the
    other one.
  - The Filler overview says how many clips are waiting out their week, and why (decision 20), with
    the holiday commercials past their holiday's need counted apart. This is
    also the one-time clean-out of an existing library: its clips get the same week.
- **A worn ad is let go once a fresh one has its place** (#5154, decision 2 of
  #3838). It is a worn clip that is [surplus](#a-full-budget-evicts-instead-of-stopping-filler), so no
  ad set counts it and no channel keeps it. It goes whether or not the disk is full, retired as an
  eviction is, with the same refusals and the same care: not while it is in a break inside the guide
  window, not when the channels or the breaks cannot be read, and only if that still holds when asked
  again right before it goes.
  - **Each arrival lets at most one ad go.** Surplus alone does not say an ad was replaced: a channel
    that takes in another decade for a day, or a set that shrinks, leaves ads surplus that nothing has
    replaced. So a clip is `fresh` on its pipeline row from its arrival until it has taken a place in an
    ad set. Where the place stood empty, it lets nothing go. Where a worn ad had it, that ad goes, and
    the same transaction clears the mark. Where another ad had it, nothing goes and the mark stays. With
    nothing arriving no worn ad goes.
  - A fresh clip settles nothing before the identity job has compared it with the others and marked it
    `compared` on its pipeline row. Until then it may be one more copy of an ad the library holds, and
    merging the two would leave the worn ad's place empty. While two copies are still to be merged
    neither is marked, and none is while a clip waits to be fingerprinted. An ad that was let go and is
    downloaded again is compared again. The copy that survives a merge is fresh only if both were.
  - This goes by the sets as they are. While only a channel of any era wants the nineties ads, fresh ads
    of any decade take their places, and a nineties channel added after that finds those gone.
  - The clips a library holds when it is upgraded are not fresh, so the upgrade itself lets none go.
  - Any other surplus ad stays while there is room, worn or not.
- **A clip on a Tunarr channel's list is not let go**, here or for
  [room](#a-full-budget-evicts-instead-of-stopping-filler), since Tunarr may pick it for any break. That
  goes for a rejected one too: it waits until reconcile has taken it off.
  - Loomarr asks Tunarr what is on the lists, not what it would put on them. A paused channel's list
    counts, since Tunarr goes on airing it. A detached channel's does not. While the household switches
    between Loomarr and Tunarr, a channel that follows it counts until the switch is done.
  - The lists are read again right before a clip on air goes, after every slower read, and before a
    rejected one goes for room, so one that joined a list during the pass stays. A list that reconcile
    has assembled and not sent yet is not seen. The files of a clip on it are in quarantine for a day,
    and the next reconcile takes the clip off.
  - While Tunarr cannot be read, no rejected clip and no clip on air goes. A switch that cannot finish
    because Tunarr is away holds them back too, until it finishes or is undone. Where no channel plays
    through Tunarr it is not asked. With no Tunarr address set the lists count as empty.
  - Letting a reel go doesn't look at the lists, since no channel airs one.
- **A retired copy leaves the catalog at once and its files a day later** (#5169). An inferior copy
  merged into its survivor, and a defective one the floor retired, can still be in a break already
  assembled or on a Tunarr list, and both play the file by its path. After the day upkeep moves its files
  to quarantine for another, as it does a let-go clip's, but not while the copy is on a list. Reconcile
  rewrites a live channel's list every few minutes, but not a paused one's. While Tunarr cannot be read
  they all stay.
  - What is on disk says what is left to do. A move that fails or is cut short is finished by a later
    pass.
  - A damaged sidecar goes first, even while the copy is on a list, though the original it named then
    stays behind: nobody could mend it, and it would hold up the originals of every other clip.
  - A file with a retired copy's bytes that arrives in a watched folder is left there, added by hand or
    downloaded, as an inferior copy's is. Filed, it would stay off the catalog and be taken for the
    copy's own.
- **A let-go clip's files go after the commit:** the playback file, the master and evidence copy only it names,
  then the sidecar last, since the sidecar is what names the others. Once all of them have gone the
  row records `files_moved_at`. A crash between the commit and the move leaves only bytes, and the
  next pass finishes the move of any row without that mark; one with it is never touched again, in
  this process or a later one.
- **A let-go clip whose file is added again is taken back** (#5129). After `files_moved_at` nothing of
  Loomarr's is left at the clip's path, so a file with its identity, in the watch folder or anywhere
  in the clip folder, is one somebody added. The next sync puts the clip back in the catalog, held,
  and starts its preparation over, so it shows in Incoming and is checked like any new arrival. Its
  row names no acquisition: it is a clip added by hand from then on, and is never let go, even if it
  is refused again or its row is pruned and made afresh. A split reel comes back as it was, finished and with
  its pieces untouched, for a person to split again. If a download brought the file instead, the clip
  is Loomarr's as before. Clips let go before `files_moved_at` existed count as moved.
  - A copy added to a watched folder before the clip's own files have moved waits where it was put
    until they have, normally within the hour. If they cannot be moved, as when the clip's sidecar is
    unreadable, it waits until that is fixed, and upkeep warns about the clip every pass. One put at
    the clip's own path in the meantime counts as Loomarr's and goes to quarantine with the rest.
  - A sidecar put back with the file stops naming the download. When the original or other copies it
    lists are not all there, it forgets those too, and the file is prepared like one with no sidecar.
    This is settled before the clip is catalogued, and a file whose sidecar cannot be settled waits
    for a later sync. The same goes for a new file no manifest claims whose sidecar leads to a
    download marked `files_gone_at`, found by the digest of the original: the original itself put back
    with its sidecar, or an earlier encode of it. While the download's files are kept, such a file is
    one Loomarr made or left behind. A file that comes from nothing the download fetched, such as
    a copy somebody mended, is theirs too. A piece of a reel is not looked up.
  - Most ads air as a re-encode with a hash of its own, so the original added back is a new clip until
    it encodes to the bytes that were let go. The re-key then replaces the old row: play counts,
    airings and download records carry over, and everything else is the new clip's. It is refused
    while the old files are still to be moved, or when the old row is a split reel.
- **Deleted files wait a day in quarantine** (`.loomarr-media/quarantine/<unix time>/`, keeping
  their path under the clip folder) before the bytes go, and the bytes count toward the budget
  until they are gone. A wrong delete is put back by moving its files from the batch to the same
  path under the clip folder; the clip is then taken back as above. A merged or defective copy is not:
  it is off the catalog for good, and the next pass takes its files again. A released original also needs
  its path written back into the clip's sidecar (`mediaAssets.sourceMaster.path`, the master's path
  under the clip folder), with its provenance sidecar moved back beside it; while the clip stays
  Ready and fetched, the next pass releases it again.
- **A failed download retries on its own** (decision 12). `filler_download_failures` holds one row
  per item that has not downloaded, keyed by the provider's id for it (a typed URL by its address)
  and carrying what a retry needs, so an item no listing offers any more is still retried. Three
  attempts fall inside a day (the first, one 6 hours after its failure, one 18 hours after that),
  then the item rests 30 days (`pipelinestate.FailureRest`) and is tried once each time the rest
  ends. A scheduled source check does not offer a resting item again; the operator's **Look for new
  clips** does. The scheduled fetch pass first queues up to ten items whose retry is due, through
  the ordinary ingest path, after claiming each for six hours so a slow download or a restart does
  not start a second copy; an item of a disabled source waits, and one of a deleted source is
  forgotten. A retried item that cannot be sized is a failure too, since it may be gone from its
  source for good and only a counted failure lets it rest; one a listing has just offered is only
  skipped, and so is any item when the source does not answer at all (yt-dlp does not tell the two
  apart, so there an outage counts). A download that works deletes the row; so does the nightly purge when
  the item's source is gone.
- **A temporary cause is never a failure.** A reservation the governor no longer grants (no room:
  `library_limit`, `host_reserve`, an unmeasurable disk) or a capacity refusal during the download
  defers the item an hour with no failure counted, and the run reports it as skipped. In the
  pipeline, a rung whose AI backend is down, busy (429) or past a call budget (`ErrAIUnavailable`)
  waits 15 minutes with no attempt spent, so the clip is neither skipped past the rung nor failed.
- **Leftover download staging is cleaned every hour** by the same rules as the storage cleanup
  route: a terminal run, no artifact depending on it, and 24 hours old. Upkeep sends it to the
  quarantine when the watch folder is inside the clip folder (the default); a watch folder set
  elsewhere can be another disk, so its staging is deleted at once. The storage cleanup route
  deletes at once too, since the operator asked for the space now.
- **A Ready clip Loomarr fetched lets go of its original download**
  ([0048](decisions/0048-a-ready-clip-keeps-only-its-airing-copy.md)). The master goes to
  quarantine first, then the sidecar keeps the master's digest, length and sparse id with no path.
  A crash between the two leaves a sidecar naming a missing file, and the next pass finishes the
  release. A clip added by hand keeps its original, and so does a clip the library re-encode still
  has to move onto the current profile, until it has. So does a clip whose airing copy is missing
  or not the bytes its sidecar records, and one whose acquisition intake has not consumed (sync
  marks it in repair when a file stops matching); each pass looks again. An acquisition with no
  artifact rows at all predates the artifact manifest and can never be marked consumed or in repair,
  so its clip's airing copy alone decides; one with rows but none for this clip keeps its original. Nothing is released until
  encoder detection has settled, since before then every host reads as software, nor while it
  settled on software on a host that measured a hardware encoder within the week. An original
  another clip still names stays until the last of them is released, and while any clip's sidecar
  cannot be read no original is released. The release, the defect floor's evidence release
  and a rewind's hold share one lock per sidecar, so none of them undoes another's change.
- **An original or evidence copy nothing leads back to is set aside** (#5126). The transcode rung
  saves both before the clip's sidecar names them, so an encode that fails leaves files that stay
  when the clip is let go. Once a day upkeep looks for them. An original goes only when the
  provenance beside it names a clip Loomarr fetched and has let go, since it is the only copy of what
  was downloaded. An evidence copy can be built again from its original, so one goes once it is a
  week old, unless a waiting split is cut from it. Clips in the folder count whether or not the
  catalog lists them, since after a database restore it does not until the next sync. Nothing goes
  while any clip's sidecar cannot be read, since that one might name it.
- **A split reel Loomarr fetched lets go of its recording once every piece cut from it is settled**
  ([0049](decisions/0049-a-settled-reel-lets-go-of-its-recording.md), #4421). Settled means every
  piece still in the catalog is Ready, rejected, dismissed or complete, the reel is off the belt and
  no split proposal is left. In one transaction the reel is reaped and its pipeline row records
  `files_deleted_at`; then its playback file and sidecar go to quarantine, and a crash between the
  two is finished by the next pass. The row stays present, so every piece's `parent_hash` resolves
  and the sync's prune spares it. A reel added by hand is kept. Splitting a let-go reel is refused
  with a 409 until a re-split can fetch it again.
- The server projects one capacity snapshot with a state (`healthy`, `approaching`, `paused`,
  `unknown`) and the actions `free_disposable_space`, `choose_another_folder` and
  `change_storage_limit`. `approaching` starts at the smaller of 1 GiB and 20% of the allowance.
  The browser does no capacity arithmetic.

### A full budget evicts instead of stopping filler

A full library budget never stops filler (#3855, decision 13 of #3838). Automatic fetching remembers
the room its batches lacked, and the governor the largest reservation it refused any other work for
`library_limit`, until one as large succeeds. The **shortfall** is the larger of the two less the
room the allowance has left, counting any overage as well (an allowance lowered below what the
library holds). A refusal for `host_reserve` is never answered this way: the host's reserve is not
the library's to spend.

A batch the disk has room for only part of is cut to that part, and the rest waits with its source,
to be taken once there is room if a set still needs it (#5142). What the rest needs is what fetching
remembers: each item as large as the one refused, up to 512 MiB in all. Without it a batch of ten
with room for one would wait for good, since one item is short of nothing. A source's next check
replaces what it asked for, and all fetching asked for ends once no ad set is short or the source is
no longer checked on its own, so a batch that is done or that nobody wants frees nothing. A person's
own check of a source leaves no such ask, since nothing fetches the rest of it later; like any other
work it can still leave the governor the one reservation it refused. So can a failed download tried
again and a rested ad that returns.

**A full catalog makes places the same way** (#5152). An unattended pass that finds the catalog at
`filler.fetch.max_catalog_clips` while a set is short asks no source, and remembers how many clips it
wanted: what the sets lack, up to one source's cap for a check, since a source may turn out to have
none and a clip let go for nothing is lost. The **places missing** are the catalog as it stands plus
that number, less the limit, so asking again every hour lets nothing more go. The ask ends once there is
a place, no set is short, or no source is due a check. A person's own check leaves none. Only
clips on air make a place (rungs 4 and 5 below), since rejects and reels don't count toward the limit.

- **Nothing goes that makes no place.** When a catalog is further over its limit than all the clips that
  may go, as after the limit is lowered or many clips are added by hand, fetching would stay stopped, so
  they are kept.
- **Nothing goes for more of what doesn't fit.** An undated ad can turn out to be of any decade. While
  most of the past week's downloads that might have been what the sets lack took no place in one, and
  there were as many such as one check takes, no clip makes way for the next. As those downloads turn a
  week old they stop counting, and another batch is tried. A download that is refused doesn't count, since
  it leaves the catalog, nor does a reel, which is never in it. One a person asked for does. A full budget
  rests in the same way (#5172): no clip on air goes for the room fetching waits for, though rejects and
  reels do, and clips on air still go for what other work lacks, such as preparing an ad that has arrived.
- **A pass that can't read the sets asks for nothing**, and leaves the rest and what was asked for before
  as they were.
- **The Filler page names the limit** when a set is short and fewer clips may go than were asked for, or
  when for a day no pass could tell which may, as while Tunarr is away. A full catalog whose sets are
  full, or that has clips to spare, needs nobody's attention.

The hourly `filler-upkeep` job reads the shortfall and the places missing after its other steps and,
while either is positive, frees room in this order, stopping at the first rung that is enough for both:

1. **Leftover download staging**, which the pass has already cleaned.
2. **Rejects** Loomarr fetched, oldest first, without waiting out their week.
3. **Reels Loomarr fetched and gave up on splitting**, the longest given up on first (#5126). Only
   one given up on since this process started: an earlier one is still owed the
   [retry each start gives it](filler-structure.md). Its leftover cut list goes with it, in the same
   transaction, and it is then let go as a settled reel is. A cut list newer than the giving up, one
   being worked, or a piece not yet settled keeps the reel. So does a person's request since to split
   it again, for the week its record is kept.
4. **Clips that fit no channel**, without waiting out
   [their week](#filler-lets-go-on-its-own). A paused channel still counts,
   since pausing resumes and must not become a deletion; a detached channel does not. A holiday
   clip out of season is not one, unless its holiday has more than it needs (decision 9). Those go
   last here, most aired first.
5. **Surplus beyond the recipes**, most aired first. The ad sets, their sizes and the clips that
   count are the ones [fetching](#automatic-fetching) fills, read for the live channels alone as well
   as with the paused ones, so an eviction does not make a set short and nothing is evicted to be
   fetched again. While a channel's recipes are short, it also keeps the
   clips nearest its era, least aired first, up to the size of its evening: more of the same is
   better than an empty break. A clip any channel keeps is not surplus. Aired counts are the
   household's, across channels.

Never evicted, however large the shortfall: a clip a channel keeps, a bumper or
station ID a channel can air, a clip in a break on a channel's timeline from just before now to the
end of the four-hour guide window (assembled as the guide assembles it), a clip on a Tunarr channel's
list, rejected ones included, a pinned clip, and a clip
added by hand (decision 15). With no channel nothing is called idle, and with no timeline
wired or no read of the coming breaks, no clip on air is evicted: only the rejects and the uncut
reels still go. While Tunarr's lists cannot be read only the uncut reels do. While the channels cannot
be read nothing goes for room, since they size the allowance. Nor is a reel or a clip on air whose files could not be moved, because
its sidecar or one that might share its files cannot be read: it would be lost for no room. When every rung
has run and room is still missing, the pass warns once a day with the bytes still short, and once a day
with the places: only a higher limit or removing clips helps then. What fetching lacks while it rests is
left out of the bytes, since a higher limit would only bring more of what doesn't fit.

An eviction is a retire, as for a reject: in one transaction the clip is removed and reaped, its
pipeline row records `files_deleted_at`, and a pin, a changed row or a hand-added clip refuses it.
The row, fingerprint and airings stay, and the consumed acquisition blocks a re-download until the ad
[may return](#automatic-fetching). The
files go to quarantine after the commit, so they count toward the budget until the day is up. Room
asked for is therefore the shortfall less what quarantine already holds and what the pass emptied
from it (the governor re-measures every ten minutes): asking again every hour must not evict twice
for one refusal. The files of a merged or defective copy count as held too, in the day before they go
there. A crash between the commit and the move leaves bytes on disk, and every pass moves
the files of any clip let go whose files have not all moved, whether or not a fetch is refused.

**Two downloaders, two gates.** Archive.org needs only `ffmpeg`; YouTube needs `yt-dlp` and
`ffmpeg`. Availability is reported per source, never as one blanket verdict, because a missing
`yt-dlp` once blocked Archive downloads that never use it.

## Pulls

A **pull** is a plan Loomarr composed across sources, persisted in the approval queue beside title
proposals, and nothing downloads until it is approved (decision
[0013](decisions/0013-filler-pulls-and-tombstones.md)).

- It carries a title, proposer, rationale, plan rows (each droppable before approval), an aggregate
  estimate and an optional annotation-only note. The note never changes what downloads.
- **Approval enqueues through the ordinary ingest path.** A pull whose sources are all off is
  refused with the switch to flip. Dropping a row before approval is part of the gate.
- **The gate binds bulk composition, not an admin's own hands.** Queueing one searched clip stays
  direct.
- **A decision commits once.** Approval compares-and-sets the pull from pending, records the
  reviewed plan, note, actor and time, and creates one queued acquisition run in one short
  transaction; the downloader starts only after commit. A losing approval or dismissal gets a
  conflict. A pending pull that already has a historical run is refused for approval (it may be
  dismissed). On startup, runs left queued or running become visible acquisition errors, never
  replayed.

**Acquisition intent chooses exact remote items (V66).** A pull starts from a versioned intent:
desired roles, era observation range, audience, geography, maximum duration, missing taxonomy axes,
source allow-list, representation quality floor, item count and the catalog reason. An omitted
constraint means not requested; an unknown candidate field is unknown, never a match; an upload
date never becomes an era.

- The default intent comes from the same `PoolReport` and per-channel coverage the Filler overview
  shows. Deterministic policy owns selection; a model may suggest terms but cannot relax a
  constraint, invent metadata or cross approval.
- Planning is metadata-only: 90 seconds, at most 12 sources and 100 candidates. Remote identity is
  `(provider, registered source id, provider item id)`; URLs are payload.
- Every source gets a disposition (`enumerated`, `disabled`, `not_fetchable`, `not_allowed`,
  `geography_mismatch`, `source_limit`, `enumeration_failed`) and every item gets one, selected or
  a stable exclusion code (already catalogued or queued, previously declined, duplicate, or an
  unknown or mismatched era, duration, quality, role, audience or taxonomy, or ranked below the
  limit). Ranking is deterministic: fitness, representation quality, diversity, then identity.
- Approval revalidates each candidate's source, policy and novelty, then hands the **candidate
  URLs**, never the collection URL, to the manifest-backed ingest path. It applies the fetcher's
  source rule (`ServesHome`), so an installation with no location approves nothing.
- Scheduled acquisition adopts this selector only after parity tests; there must not be two ranking
  algorithms. Intent chooses promising evidence; it does not certify it.

**A starter pack fills a new install's first breaks.** `GET /v1/filler/discover?collection=<id>`
lists a curated Archive.org collection; the operator keeps or excludes rows and only the survivors
are fetched through the ordinary ingest path. It is a listing, not an acquisition; it is the
discovery path with a different argument, not a parallel one; and it is never required ("Start
from scratch" is always offered, and a vanished collection degrades to an empty list with the
reason). The starter collections are product-curated seeds that may change with a release, not
operator configuration.

## The clip lifecycle: held, then Ready

- **held:** recorded but not playable while required runtime work is incomplete or failed.
- **Ready:** exact playable bytes, enrollment authority and placement were committed together by the
  terminal-ready operation. Only Ready clips enter a pod.
- **not usable:** an objective failure, a positive non-filler finding, a composite container or
  removal.

Enrollment authority comes from enabling a source, opting a folder or library into filler, or
queueing one item. It is captured when the clip enters the conveyor, so disabling a source later
stops future work without rewriting outcomes. Nobody is asked for per-clip approval because an
optional classifier could not name the role.

**Role and placement are separate.** A commercial, promo, PSA, trailer, interstitial, political ad
or news segment places in the break body; a bumper or station ID places as a bookend. Enrollment grounds break-body placement for
an unclassified clip without relabelling it. Composites and programme excerpts are not playable. An
explicit channel kind filter still narrows to known roles.

The terminal operation atomically stores placement, clears the hold, settles the conveyor as Ready
and appends the activity outcome. Retries are idempotent; stale identity rolls back.

**Incoming** is `GET /v1/filler/incoming`, three disjoint groups: **preparing** (machine-owned rows),
**needs help** (current split choices backed by split confirmation) and **recently ready** (Ready
within `filler.incoming.ready_window`, default `24h`, one hour to 30 days, hot-applied; the resolved
window is returned with the projection). Each group is counted by the predicate that returns its
rows, and row arrays are capped at 100 with separately counted totals. Ready clips age out of
Incoming but stay in the Library. Rejections, retries, provider failures and optional enrichment
stay in the preparing group's processing details. Bumpers, station IDs and compilations are never
"add tags" tasks.

A row carries one server-owned sentence. Its panel may reveal **Processing details**: the server's
ordered stages, each with a name, outcome, time and safe explanation, routine skipped stages behind
**Show skipped steps**. Only the active stage may carry progress: an exact 0–100 value when
measured, indeterminate otherwise, never percent Ready or an ETA. The projection never exposes a
private path, raw error, transcript, model response or credential.

## Media gates

Objective failures are handled automatically, with no badge or decision. Only content anomalies
that may be intentional go to a person.

**Rejected at the scan boundary**, never catalogued: shorter than 10 seconds, no audio stream, or no
video stream.

**The transcode pass inspects what it already decodes.** `blackdetect`, `silencedetect` and
`freezedetect` ride the mezzanine encode's filter chains and their intervals go into the sidecar.
The encode writes the profile marker and the report together; a sidecar with the marker but no
report is not a finished encode, so the rung encodes it again.

- At least 90% black or 90% silent is a hard reject, recorded with its coverage.
- A black or silent span of at least 5 s, or a frozen span of at least 10 s, goes to review.
  Freeze alone never auto-rejects. For a clip Loomarr found, review is a fail (doubt means drop,
  #3838 decision 18): the clip is rejected as `undecided`, the measured span is its detail, and
  upkeep lets it go after the reject rest. A clip an operator added keeps the review.
- **Dead air at the edges is left off the air, not cut from the file (#3384).** Black that is also
  silent and touches a clip's start or end is dead air; each pipeline pass gives every airable clip
  without one an **air window** from its playback report, leaving 0.2 s of the dead air at a
  trimmed edge. Pod assembly books the window's length and playout seeks to its start, so a break
  shows no seconds of black between spots. Black under sound is a voice-over or closing line and
  stays; a report not on the clip's timeline, or a window under half the clip, airs it whole. A
  stored break whose clip's window changed plans again. On one install this left 87 s of dead air
  in 80 of 169 ready clips off the air. The file stays as it is: most ready clips have released
  their original, and a library re-encode (#2121) would otherwise have to carry each trim forward.
- Review holds the clip out of rotation before the review row commits; a store failure leaves the
  row runnable and the persisted report re-emits the verdict without decoding again. A found clip's
  review is a reject instead (above), recorded through the ordinary reject path.
- Intervals are unioned and clamped to the probed duration; an open trailing event closes at the
  duration.

**Loudness is measured at ingest and corrected at playout**, target `filler.target_lufs`
(−23 LUFS), by one rule, `measure.LoudnessCorrection` in `internal/media/measure` (#2032). Files are never levelled on disk.

- The playback derivative's integrated loudness and true peak are measured at ingest. Derivative
  verification refuses a clip with audio but no valid measurement, so every new clip is measured.
- At air time a clip gets one static gain, `min(target − measured, −1 dBTP − truePeak)`. A boost is
  at most +6 dB, and a cut at most −20 dB, which only guards against a broken measurement.
- A clip needing more than the +6 dB boost limit is refused at the transcode rung as `too_quiet`.
  Raising it further would raise its hiss too. The limit is calibrated in #2034. The floor ignores
  the peak ceiling: a clip the ceiling holds short of the target airs slightly quiet, not clipped.
- The old on-disk levelling switch under `filler.conditioning` is removed. A saved value is ignored.
- Clips published before measurement existed are re-processed through the app (rewind or a fresh
  download); there is no compatibility path that airs them uncorrected on purpose.

**Brightness is measured by nothing and fixed by nothing.** A dim VHS transfer is what the source
looks like, and unlike loudness a correction could not be undone at playout.

**Language is a background job that rejects** confident non-target speech (maintainer,
2026-08-03). It runs after the clip is catalogued; inline would turn a folder scan into hours on
arm64.

- **Silence never rejects.** A wordless visual spot has no language and is often the best filler.
- A model handed silence guesses arbitrarily (a live run tombstoned two clips after sampling tape
  leader at −70 LUFS). So an ordinary commercial is inspected in full and longer recordings use the
  middle 30 seconds; a span below −50 LUFS (`ebur128`) is never asked about; and both backends need
  at least one non-empty transcribed segment before accepting a language.
- **One speech-recognition choice serves language and transcripts:** `asr.provider = whisper`
  (default; vendored `whisper-cli`, free, offline) or `hosted` (an OpenAI-compatible
  `/audio/transcriptions` endpoint with `verbose_json`). `ASR_URL`, `ASR_MODEL` and
  `ASR_API_KEY[_FILE]` may name a dedicated service; a blank URL reuses the hosted AI service, and an
  explicit speech URL never inherits the main AI key. Hosted audio leaves the house and may cost
  money, so it is opt-in. Ollama has no audio input.
- **An unavailable backend is a skip, not a retry.** The rung records why and the clip advances;
  backoff is for a backend that ran and failed. The Filler settings show the same reason beside a
  disabled expected-language control. On arm64 local Whisper is too slow to be useful, so the
  feature is off by default there.
- The seam is `MediaTools.Transcribe(ctx, file, startMs, endMs)`; hosted is a second implementation
  behind it.

## The defect floor (#2034)

The floor judges what a clip actually shows and sounds like, against a bar set by its era. A
1985 ad is held to good tape and a 2015 ad to real HD. Stated resolution and bitrate are never
inputs. Its verdicts are enforced at admission and on every re-check (see
[Enforcement](#enforcement-2036) below).

- **One bounded pass per clip** (`tools.MeasureDefects` in `internal/media/tools`) measures the file that airs. It is
  a pass of its own rather than a branch of the playback transcode. Re-checks have no transcode
  to ride, and `cropdetect` logs every sampled frame, which in the transcode's bounded log would
  push out the black and freeze evidence the publish gate reads.
- **The picture is measured inside its active area.** A first, 2 fps pass runs `cropdetect` over
  the clip and takes the union of the non-black picture (`defects.ParseActiveArea`). Black borders
  aligned to the coding blocks read as block edges, and letterboxed widescreen is common in SD-era
  ads, so measuring the whole frame failed good clips. A box under 32 pixels on a side falls back
  to the whole frame.
- **Picture detectors sample the active area at 4 fps:**
  - `blockdetect` for compression blocks;
  - `blurdetect`;
  - `signalstats` temporal outliers for tape dropouts and sparkle;
  - two upscale scores: luma SSIM of each frame against itself shrunk and enlarged again, once by
    half and once by a quarter.
- **`idet` reads every frame.** Interlace is measured as how far one field order leads the other.
  Woven fields keep one order, while fine detail fools `idet` evenly both ways.
- **Sound is measured by `astats` over 16-bit samples**, so a clipped track flattens at full
  scale.
- **Eras fall into three bands:** tape (before 1995), SD (1995–2009, and any unknown era) and HD
  (2010 on).
  - Blocks, combing, windowboxing and clipping are rip damage, so one bar holds in every era.
  - Softness and dropouts are era texture, so their bars relax with age.
  - Upscaling is judged on the half-size score in the HD era. Good tape and SD have no detail at
    half size, so older eras are judged on the quarter-size score, where only a tiny source
    enlarged reads close to 1.
  - Letterbox and pillarbox are an aspect ratio. Windowboxing needs a border on both axes.
- **Each picture check has two bars.** Below the lower bar is a pass, above the upper bar a fail,
  and between them borderline. The worst finding is the clip's outcome. Too little picture (under
  two seconds of samples) is undecided, never a pass. Clipping has one bar: the judge sees stills
  and cannot hear, so sound is settled by the detector alone.
- **The bars are provisional** (`floor-v3-provisional`), fitted to a committed synthetic corpus
  (`defects.CorpusVersion`). Each case is an invented clip damaged in a known way at a known
  severity (`testkit.FillerDefectClip`), labelled pass or fail per era by how it was made, before
  anything was measured. `TestDefectCorpus_ScoresEachEraBand` scores every era band: no clip
  labelled pass may fail, and at least 90% of those labelled fail must fail or go to the judge.
  - A corpus version is immutable. A disagreement is a bar to recalibrate, never a label to change;
    new cases need a new version.
  - The corpus proves the direction of each bar and catches regressions. Absolute readings depend
    on content, so the household labelling report recalibrates the bars on real clips that never
    leave the machine.
- **Cut-off start and end are recorded, never judged (#2034).** Each measurement keeps the first
  and last sampled frames' luma and the first and last 100 ms of sound's level
  (`defects.FramingEvidence`, versioned on its own as `defects.FramingVersion` so recording it
  re-measured nothing). No check reads it: the floor retires and deletes clear fails, and a real
  advert may open on a music sting or a bright card. It becomes a check only after household
  labels calibrate it. Corpus v2's `recordOnly` cases (`cut_start`, `cut_end`) are scored on that
  evidence, not on the outcome.
- **A vision model rules on the borderline band** (`filler.VisionDefectJudge`). It sees six stills
  spread across the clip, the names of the borderline checks, and what a fair bar is for the era.
  It answers pass, fail or abstain with a reason (`defects.JudgeVersion`). The record keeps the
  ruling and a final verdict (`defects.Decide`):
  - pass, fail or undecided straight from the detectors outside the band;
  - the judge's pass or fail inside it;
  - **fail when the judge abstains, or when no vision model is configured**, each with a reason that
    says so. A "no judge" record is put to the judge once one is configured; an abstention only to
    a different model (provider and model), since the same one would answer the same;
  - **pending** when no ruling came back. The next pass asks again (#548).

  The judge is asked after every clip is measured, at most six times a pass, clips with the fewest
  failed asks first. A failure of the judge itself (an outage, a spent budget) ends the asking for
  the pass. A failure that belongs to the clip (stills that cannot be read, a garbled reply, no
  known length) is counted against the clip and the next one is asked, so a clip the judge keeps
  failing on waits behind the rest instead of taking every turn. A garbled reply is not an
  abstention: the model did not decline. The model's reason is stored as valid UTF-8 with no
  control characters, cut to 200 runes.

  The judge is the vision rung's model (`filler.vision.*`), so it needs vision switched on, and a
  ruling names the model the endpoint actually serves. Each hosted look is reserved in the filler
  inference ledger (#551) at `filler.defects.judge_look_cents` before the call and settled outside
  the pass's context, so a shutdown does not lose a paid answer. A reported charge is recorded
  even on a failed call; a hosted call that reported none counts at its reservation, failed or
  not, since a provider may bill a call that timed out. The per-look ceiling is what is reserved,
  not a hard cap: a charge above it is recorded and counts toward the day. A look waits once the
  day's metered filler spend would pass `filler.defects.judge_daily_cents`. An operator-run
  endpoint (Ollama, or an OpenAI-compatible server on the operator's network) reserves nothing,
  whatever its provider is called. A ruling survives a re-assessment that asks the same question
  (the same band and borderline checks), so a recalibration that moves no clip in or out of the
  band costs no new look.
- **Records are versioned** (`filler_clip_defects`). The `filler-defects` job runs every five
  minutes (`job.filler_defects.schedule`) and handles each kind of staleness differently:
  - no record, or one under an older measurement version: measured, within a bounded decode
    budget, held clips first since admission waits on them;
  - a newer floor version or a corrected era: judged again from the stored readings, with no
    decode.

  A re-key drops the record, because it describes the old bytes, and so does merging a copy into
  its survivor.
- **A clip that cannot be measured is recorded as undecided, with the reason** (no picture, a
  stream the decoder rejects). It is not retried every hour, where it would keep spending the
  budget ahead of healthy clips. A new measurement version measures it again. A failed read of the
  records stops the pass rather than treating every clip as unmeasured.
- **The pass runs with `-noautorotate`.** ffprobe reports the coded frame size, and a rotated
  phone clip decoded upright would not match it.
- **The household report** (`filler.DefectReports`, `GET /v1/filler/defects`, admin only) shows
  what the floor would retire on this install and every measured clip's findings, worst first.
  - The maintainer labels a measured clip pass or fail (`PUT`/`DELETE
    /v1/filler/defects/{clipId}/label`). The label is stored on the clip's record, in the same
    statement that stamps it with the era the record was judged against. Measuring again keeps it;
    a re-key or merge drops it with the record.
  - The report scores the stored records against the labels per era band (`defects.Score`), the
    judge's rulings included. A label for an era band the clip is no longer judged in is shown but
    not scored.
  - Labels and real clips stay in the install's database: the repository is public, and only the
    synthetic corpus is committed.

### Enforcement (#2036)

- **Admission waits for a verdict.** The `defects` rung runs after split and before
  enrichment, so a copy that fails costs no transcription or hosted look. It measures nothing
  itself: it waits, spending no attempt, until the floor job has a current record for the clip's
  bytes and era. The floor measures a held clip only once its conveyor reaches this rung, so the
  bytes are the transcoded ones that air and a whole break is judged through its cuts, never as
  one ad. Then the rung admits a pass or an undecided clip and refuses a fail as `defect`, with
  each failing check against its bar as the detail. A `defect` refusal is hard: there is no
  override.
- **Only a fail that stands is acted on.** That is the detectors' own fail or the judge's fail
  ruling. A borderline clip failed only because no judge could rule (none configured, or it
  abstained) goes to review with its findings: nothing automatic would settle it. For a clip
  Loomarr found that is a fail (decision 18), rejected as `undecided`; only a clip an operator
  added waits as a review. An admitted ad in that state keeps airing and keeps its file; the floor
  rules on it again once a judge can.
- **A failing copy on air is retired.** A held copy is refused at the rung, which settles its
  conveyor row; the floor retires only published copies. Each pass retires every one whose verdict
  fails and stands. In order:
  1. The copy is fingerprinted, if it never was. A copy that cannot be
     fingerprinted waits for a later pass, because deleting it would lose the ad rather than ask
     for a better copy.
  2. The row is tombstoned and reaped in one write (`RetireDefectiveCopy`), so nothing airs it and
     a sync that no longer finds its file keeps the row.
  3. Its playback file, sidecar, and the master and evidence copy only it names stay for a day, then
     [upkeep takes them](#filler-lets-go-on-its-own), as after a creative-identity merge. References
     are counted over every clip, removed ones too, since a removed clip can be restored. A copy
     identity merged away mid-pass is skipped.

  Bulk restore, review restore and pipeline retry all skip a reaped row, since its files are gone or
  about to go.
- **The retired rows are the "wanted: better copy" list** (`ListWantedCopies`). Each keeps its
  fingerprint, its defect record and its airings. Every newly published copy from any source meets
  the list in the creative-identity pass. A copy that is the same ad as a wanted one takes its
  place through the ordinary merge: the wanted row's airings, plays and pins move to it, so the
  ad returns to rotation where it left, and leaves the list.
- **The best copy is the cleanest.** After a copy added by hand, creative identity ranks copies of one
  ad by their defect findings: fewer checks near or past their bar wins, then resolution and the rest
  of the ladder. A cleaner copy of an ad already on air replaces it the same way, keeping its history.
- **An admitted clip keeps its playback copy, and its source master until upkeep releases it.** The
  floor's next pass drops its evidence copy: the sidecar stops naming it first, then the file goes
  once no sidecar names it. Screening and split read evidence before admission, and every later
  check reads the playback file. A rewind to split or screening on such a clip starts at the
  transcode instead, which rebuilds the evidence copy from the master. Once a fetched clip's master
  is released ([Filler lets go on its own](#filler-lets-go-on-its-own)), a rewind to screening or
  earlier retires it instead: it comes off air as a `retired` reject with no retry, upkeep deletes
  its files when a reject's week is over, and the fetcher's top-up replaces it. Later rungs read
  the playback copy and still rewind.
- **Breaks hold up while the pool refills.** A purge shrinks the pool below its target, and the
  fetcher fetches toward the target again. Meanwhile pod assembly fills a break in this order:
  1. a rested ad;
  2. an ad still resting, least recently aired first, never twice in one break and never beside
     another version of itself;
  3. the channel's station material (bumpers and idents, resting or not);
  4. the embedded card, which has no file.

  As the pool reaches target, rested ads fill every break and the lower rungs go unused. The lower
  rungs only fill breaks: a channel with no ad that fits at all, such as a Christmas-only catalog
  in July, has no pool and gets no breaks.

## Source evidence and playable media

A convenient rendition is not source evidence, so every clip that reaches transcode has three media
roles (decision [0028](decisions/0028-source-evidence-and-playable-media.md)):

| Role | Use | Contract |
| --- | --- | --- |
| **source master** | exact acquired or supplied bytes; provenance, reprocessing, recovery | immutable, identified by full SHA-256 and byte length, never replaced |
| **evidence derivative** | inspection, segmentation, OCR, transcription, model input | reproducible from the master under one versioned recipe; no loudness or cosmetic change |
| **playback derivative** | what Tunarr or internal playout reads | H.264/yuv420p, AAC stereo 48 kHz, fast-start, bounded GOP; its measured loudness drives the air-time gain |

- The master is copied and hashed into `.loomarr-media/masters/<sha[0:2]>/<sha[2:4]>/<sha><ext>`
  under the filler filesystem before any derivative publishes; the scan never treats it as
  playable. Collisions, non-regular objects, escaping paths and incomplete copies fail closed, and
  every reuse re-verifies the bytes.
- The playback sidecar carries one versioned media-asset manifest binding the master and each
  derivative's role, input and output digests, recipe id and digest, tool identity, duration,
  streams and QC. Reuse requires every fact to match and the file to re-verify; paths are never
  identity. A rebuild recovers these relations without a database or repeated analysis.
- A consumed acquisition's master digest and its playback clip hash are verified separately; they
  are never compared with each other.
- **Archive picks a source representation**, not the cheapest file: originals over derivatives,
  then complete duration and dimensions, larger dimensions, plausible bitrate, byte length and
  filename. Unknown facts never beat observed ones, and the choice travels in provenance.
- **Recipes say exactly what changed.** The evidence recipe normalises timestamp origin and selects
  one video and one audio stream, and does nothing else implicitly. Any restoration transform needs
  its own recorded recipe and measurement. Both derivatives are built from the master, staged,
  fully decoded and checked, then atomically named; a failed check holds the clip and keeps the
  master.
- A master goes with the one clip whose sidecar names it: an inferior copy merged into its
  survivor (#2033), a defective copy retired (#2036), or a fetched reject let go (#3855). A Ready
  fetched clip's master is released by upkeep
  ([0048](decisions/0048-a-ready-clip-keeps-only-its-airing-copy.md)); the sidecar keeps its
  digest and length with no path. A hand-added clip's master stays. An admitted
  clip's evidence copy is dropped and rebuilt from its master on demand (see
  [Enforcement](#enforcement-2036)).

## Conditioning evidence for split children

Split children are measured, not trusted (V64, V65). Structure decisions are in
[filler-structure](filler-structure.md).

- **Measurement is evidence, never authority.** The media-tools inspector measures one bounded local
  artifact, optionally against one parent and up to eight intended cuts: container and per-stream
  duration and start, exact video cadence, A/V start and end skew, integrated loudness and true peak
  (a closed finite or digital-silence state), black, silence and freeze intervals, and signed
  per-stream edge errors against each cut. Unavailable is a first-class result, never zero. It has
  no verdict, threshold, rewrite or admission authority. Every fact is on the file's container
  timeline, which starts at `format.start_time` (a mezzanine starts at the AAC priming offset), and
  a conditioned child's durable quality evidence is its staged file's own measurement.
- **Its limits are part of the interface:** each input at most 1 GiB and 120 seconds, at most eight
  streams and eight cuts. Inputs are opened once without following links in any path component and
  snapshotted, so every tool reads the same bytes. Tool output must match the exact anchored
  detector and loudness grammar; anything malformed, duplicated or out of shape fails closed.
- **Lineage is written beside every child** at split confirmation: parent content identity and the
  reviewed interval. The transcode rung measures the cut bytes before rewriting and the staged
  replacement after, both against that interval, and the sidecar carries lineage and both
  measurements. A rebuild restores the parent relation from the sidecar; valid child lineage is what
  marks the parent composite, independent of scan order.
- **Publication is staged and reversible.** Confirmation snapshots the parent, cuts and sidecars the
  whole generation in hidden staging, and publishes held, tombstoned, non-runnable children. One
  store transaction files the parent, activates the child pipelines, consumes the proposal and
  switches generation, under a durable expiring proposal claim with a fencing token. Any failure
  removes the new media before its sidecar; a failed removal keeps the evidence as quarantine.
- **A pending re-key is a hold.** A conditioned replacement's sidecar carries a `pending` record
  until the catalog re-key commits, and the pre-rewrite sidecar records `supersededByHash`, so a
  crash or a failed cleanup never leaves an airable duplicate.
- **Full byte comparison at every reuse boundary.** Matching sparse ids never proves two artifacts
  equal.
- **Strict shape at the application boundary.** A conditioned child needs exactly one audio and
  one video stream, complete timing, cadence, skew and loudness, and one cut comparison with every
  edge available. Post-rewrite parent edges are derived by checked integer arithmetic in media-tools
  (`derivedParentEdgesAfterRewrite`), because re-encoded packets cannot be matched to the parent.
  Anything missing holds the child for review; cancellation is checked at every boundary and
  follows the same path.
- **The sidecar is the restart record**: a child with complete valid evidence is not decoded again;
  damaged or incomplete evidence holds.

## Acquisition runs and filler readiness (V59)

- **Every accepted download creates a durable acquisition run** first, recording trigger, source or
  pull, counts and state. Its id travels in the sidecar, through splitting, into each pipeline row,
  so reconnecting clients read history from the store; SSE is only a hint. A run that cannot be
  persisted does not start. Startup marks runs left active as interrupted errors.
- Acquisition work is owned by the application generation: request disconnect does not stop it,
  shutdown cancels and awaits it. Compilation detection records a durable operation keyed by the
  `jobId` from `POST /v1/filler/split`.
- **The Filler overview is one server-owned readiness projection** from fetch limits, the pipeline
  overview, the playable pool, per-channel coverage and recent runs. It returns one next action, in
  order: repair a stopped acquisition path, retry failed machine work, make pending decisions, fill
  an empty pool, improve the weakest channel, or nothing. Clients render it and never reconstruct
  health from counters.
- A channel's Filler section shows its saved coverage first. Per-clip overrides stay collapsed as
  **Prefer on this channel** and **Exclude from this channel**. Every real clip in a break preview
  plays through the content-hash media route; preview never stitches a pod asset.
- Clip details show the source's label, with the id kept for transport. File facts come from the
  sidecar's validated playback lineage, never from `ffprobe` during a read.
- Acquisition is not readiness: none of this weakens enablement, limits, grounding, required checks
  or the held-to-Ready transition.

## Staged, not wired

These packages are built and tested, and no install runs them. A guard test
(`internal/stagedimports_architecture_test.go`) holds each to the importers it has, so wiring one
updates this table in the same change.

| Package | Imported by | Wiring seam | Needed before wiring |
| --- | --- | --- | --- |
| `filler/screening` | `filler/records` | register `SegmentScreeningStage` in `internal/app/buildfiller.go`; the `screen` rung is already on the ladder and records a skip | evaluators that can authorize each safety axis, and a release certification (without one, a child that passes is held) |
| `filler/structure/assessment` | `filler/screening` | a window runtime in the split stage | a qualified long-source structure path |
| `filler/structure/window` | `filler/records`, `filler/structure/assessment` | the same window runtime; `records` already keeps its call ledger | the same |

## AI assist

Optional and opt-in, under the suggester's grounding rule (only clips that exist in the catalog):
classify and tag ingested filler, and assemble pods matched to a block while flagging gaps such as
a channel with no toy adverts from its era.

## Tests that pin this

Formerly `design.md` §19.

- Catalog sync lands clips with duration and metadata. AI tagging and pod assembly are grounded:
  they only reference real catalog clips. Pod behaviour is pinned in
  [scheduling](scheduling.md#tests-that-pin-this).
