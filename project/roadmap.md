# Beta release roadmap

Roadmap owner: [#1105](https://github.com/loomarr/loomarr/issues/1105). Beta.6 release
execution: [#1371](https://github.com/loomarr/loomarr/issues/1371), coordinated through
[#1204](https://github.com/loomarr/loomarr/issues/1204). Planning baseline: 2026-09-20,
accepted main `b1d8d46c15768c4c9d7175fabaa79563c7dfc577`.
`PROGRESS.md` owns current phase status; this document owns the release sequence and exit criteria.
Existing design documents and issue acceptance criteria retain their authority.

## Current release sequence — 2026-12-27

Beta.9 was published on 2026-12-27. The maintainer agreed what follows it:

1. **Beta.10, commercials that look after themselves**
   ([milestone 8](https://github.com/loomarr/loomarr/milestone/8)). A full filler budget frees itself
   again (#5126); then filler nobody can use is cleared out, each channel is fetched what it is short
   of, and ads that have aired enough are retired (#3838, steps 3 to 5). With it go the faults a
   viewer notices: #5123, #4509, #4432, #4567, #5127, #5128 and #3357.
2. **Beta.11, client devices and the new Watch screen**
   ([milestone 7](https://github.com/loomarr/loomarr/milestone/7)). The Cross (#4722) with the phone
   and TV apps, once the maintainer has settled its design.
3. **After that**, the rest of channel growth (#4140).

General filler certification (#945) has no release assigned. It is parked, not waived.

## Beta.8 release scope — 2026-10-02

The maintainer-approved [beta.8 household contract](release/beta8-household-acceptance.md),
tracked by [#1512](https://github.com/loomarr/loomarr/issues/1512), supersedes the older beta.8
allocations and universal qualification prerequisites below. Beta.8 is on-demand playout for the
household Arc deployment with one or two Web/Shield viewers. Safe deployment, artifact integrity
and the bounded household check block the final tag. Strict cross-hardware performance,
full-capacity churn and the 24-hour soak remain follow-up qualification with unchanged benchmarks.

Earlier references below assigning general filler certification to beta.8 are historical
allocations, not additional beta.8 release gates.
`PROGRESS.md` owns qualification status; this scope decision is not a release or a passing report.

## Historical release baseline and intent

At the 2026-09-20 planning baseline, the latest published server release was
[v0.2.0-beta.5](https://github.com/loomarr/loomarr/releases/tag/v0.2.0-beta.5), tagged at
`0019257f42556101fa0a16743e70b6c459725c40` on 2026-09-10. The default desktop Guide repair
[#1202](https://github.com/loomarr/loomarr/pull/1202) is accepted after that tag. The idle encoder
capability repair [#1201](https://github.com/loomarr/loomarr/pull/1201) remains in protected
integration at this baseline. Neither repair is present in the published beta.5 image.

Beta.6 was published on 2026-09-22. On 2026-09-24 the maintainer made **beta.7 a stability and
bug-fix release**, and the general filler certification program moved intact to **beta.8**. The
remaining planned server releases are **v0.2.0-beta.7 and beta.8**; the beta.5 section below
preserves its accepted release contract and explicit carry-forwards. Android TV keeps its separate
version authority in `web/apps/tv/android-release.json` (currently `0.1.0-beta.5`); each release
candidate records the exact server/client pairing and follows the existing protected promotion
workflow. This plan neither edits versions nor publishes a release.

The household outcome remains: create a Channel that matches the request, understand what will
happen, watch reliably, and improve it without constant intervention. Use readiness gates rather
than unsubstantiated calendar dates. A failed required row holds that candidate; an optional item
can move without weakening the release's promised outcome.

| Release | Viewer/operator outcome | Primary gate owners |
| --- | --- | --- |
| **beta.5 — Trustworthy creation and playback** | Understand the request, explain uncertainty and launch readiness, recover cleanly, and watch the accepted changes on the declared household setup. | #1103, #1044, #1098/#1068, #1015/#494, #1097/#1037; approval safety #955 and applicable release prerequisites #688/#661/#1162 |
| **beta.6 — Household filler release** | Ingest real Archive.org and operator-authorized YouTube media, let the shipping pipeline screen and enrich it automatically, and prove useful clips reach real breaks and play on Web and an Android TV emulator. | #1371, #1204, #741 |
| **beta.7 — Stability and bug fixes** | Filler actually reaches breaks and acquisition progresses again; the Guide loads without blank waits; TV playback recovers and reports its errors; local AI calls finish within their budget; the Queue page has one clear purpose. | Milestone [beta.7](https://github.com/loomarr/loomarr/milestone/4): blockers #1391/#1392; #1393–#1408, #688, #1040 |
| **beta.8 — General filler certification and sustained use** | Generalize safe unattended admission beyond the accepted set, then preserve preferences and resources through repeated curation and ordinary maintenance. | #548/#549/#555, the structure/spoken/written/visual/audience/enrichment authorities, #498/#497, #749, #970, #1104; carry forward #1037/#1097 |

These are release outcomes, not a serial queue of one PR per issue. The many filler issues include
parents, delivered tooling and independent evidence tasks. Reuse accepted code; complete the
remaining clauses instead of rebuilding the old stack or treating every open issue as missing code.

## beta.6 Monday release cut — 2026-09-21

Beta.6 is the active release goal. [#1371](https://github.com/loomarr/loomarr/issues/1371) narrows
the release to a useful, honest household slice instead of making the entire general-certification
program a prerequisite for one beta. [#1204](https://github.com/loomarr/loomarr/issues/1204) remains
the integration record and [#741](https://github.com/loomarr/loomarr/issues/741) owns the exact
content decision. Execute in this order:

1. Feed the measured reserve through deterministic media, duplicate, language, and suitability
   checks, with the configured model filling descriptive metadata. Record exact output identities,
   deterministic outcomes, and model/prompt identity for the metadata it supplied. The model is not
   a readiness authority. Do not build a parallel clip-review application.
2. Ingest real Archive.org media and operator-authorized YouTube media through the shipping source
   path. Preserve provider URL, source identity and available rights/provenance as metadata without
   making household playback wait for a licensing decision.
3. Prove the pipeline-produced set completes preparation, metadata enrichment, Library publication
   and placement into a real eligible break. Missing optional model metadata does not block a clip
   that passed the deterministic readiness gates; no legacy path or broad allow-list may fill gaps.
4. Spot-check representative exact outputs in Loomarr, then play them on the shipping Web client and
   one explicitly named Android TV emulator. Record useful failure and recovery behavior, not screenshots alone.
5. Bind the release commit, image and client identities, selected clip/output identities, installed
   journeys, rollback procedure and remaining limitations into one GO/HOLD packet before tagging.

This cut grants no new provider spend, truth decision or general admission authority. The complete
unattended-admission certification program moves intact to beta.8; it is not silently waived.

## What the delivery already provides

| Accepted work | Evidence | Consequence for this plan |
| --- | --- | --- |
| Named membership, source-backed scores, date meaning and request recovery | #1151, #1156, #1158 | Start with current main; the old planner integration backlog is no longer the frontier. Remaining score semantics and partial-Intent clarification have separate owners. |
| Discovery lifecycle and outcome attribution | #964 | Reuse its measurements for #498 and #1104; repeated household qualification remains. |
| Continuous raw/live AAC and strict playout certification | #1157; full protected queue `34341681693` | Reuse the accepted harness and repaired finite-output/epoch handling. The generated 106-Channel, capacity-four result does not establish deployment capacity. Prepared HLS remains process-free. |
| Exact acquisition, quarantine, derivatives, structure, safety projections and sole admission/publication authority | #1130–#1139, #1142/#1143 | The replacement pipeline is integrated. Missing/uncertified evidence holds media; there is no legacy admission fallback. Real certificates, written projection, enrichment and activation still need applicable acceptance. |
| Incoming workspace and holdout/quarantine authority | #1141/#1144 | Extend the existing interfaces for the complete source-to-air journey; do not recreate a second workbench. Tooling and proposed labels are not independent truth. |
| React Native Shield acceptance, Internal distribution and Linux Docker discovery repairs | #970, #1078, #1150; current client plan | Keep the accepted React Native client. Use the repeatable Android TV emulator journey for beta.6; physical Shield review remains post-beta confidence work. Web migration remains open. Do not resurrect the retired Compose path. |
| Proportional verification, dependency patches and concurrent delivery workflow | #1154/#1155, #1120 | Keep affected PR checks, protected integration gates and parallel disjoint work. #1050 remains a measured build-speed improvement. |

## beta.5 — Trustworthy creation and playback

**Status:** published as `v0.2.0-beta.5` on 2026-09-10. This section retains the accepted release
contract. Open parent and evidence issues continue under their assigned later-release scope; their
open state does not revoke the published beta.5 acceptance packet.

Complete these lanes concurrently, with one owner for overlapping planner/scorer/UI interfaces:

1. **Reference journeys first — #1103.** Freeze named-block, genre/era movies, family, single-show
   classics and seasonal examples through existing testkit/evaluation seams. Assert concrete
   identities, episode/order/date semantics, availability and repetitions. This complements all
   existing certification families; five attractive demonstrations do not replace the full suite.
2. **Honest creation — #1044, #1098 and #1068.** Preserve useful terse requests while exposing
   partial understanding or asking for clarification. Separate Intent adherence, optional diversity
   and unknown evidence; do not reward off-era spread as alignment. Ship the coordinated launch,
   acquisition and repeat-runway outlook. Reuse #1156 recovery and #1158 date semantics. For bare
   named blocks such as TGIF, automatically discover trustworthy source evidence through the existing
   grounded retrieval path; model memory does not establish membership. Missing or conflicting
   evidence remains explicit uncertainty. Qualify this through #1015/#494.
3. **Prepared readiness and playback — #1097/#1037.** Reconcile the implemented current/next planner
   and its 100-Channel seam test with every remaining clause: default storage budget, convergence,
   restart/schedule changes, capacity-scaled preparation and foreground preemption. Qualify the
   exact declared hardware/profile with the existing 100+ configured-Channel HLS/raw churn harness,
   measured active capacity, cleanup and percentile artifacts. The maintainer deferred only raw
   MPEG-TS prepared startup p95 targets (below 100 ms to first transport byte and 500 ms to first
   decoded frame) to beta.8. Keep the original certifier, thresholds and failed reports. Raw validity,
   continuity, admission, capacity, recovery and cleanup remain required. Prepared HLS timing and
   the existing shipping-browser budgets remain beta.5 requirements.
4. **Approval and login correctness — #955/#688.** Finish durable atomic pull approval/queueing,
   including concurrent decisions, persistence failures and restart. Admission atomicity from
   #1142 does not satisfy pull approval. The Emby header/offline-verifier repair already exists;
   #688's remaining release/homelab login acceptance needs evidence rather than another implementation.
5. **Release preparation.** Qualify the supported current provider/build with #1015 and #494;
   retain unchanged semantic, latency and resource gates. Complete applicable #661 exact-artifact
   redistribution evidence and documented source distribution mechanics; a separate qualified
   legal/NOTICE reviewer sign-off is not required following the maintainer's beta.5 scope decision.
   Resolve the newly tracked Metro/image-size dependency exposure
   and compatible remedy or explicit release-scoped disposition in #1162; GitHub currently lists no
   patched version. This is a locked-dependency finding, not a demonstrated deployed-service exploit.
   Prepare the installed Shield/browser acceptance packet.

**Exit:** the five journeys exercise creation through actual scheduled playback with honest
sparse/acquisition/clarification states; the complete current-provider gate passes; declared-profile
readiness and every non-deferred churn requirement pass; concurrent pull approval is durable; applicable login,
artifact and installed-client acceptance is recorded. The candidate identifies precisely which
filler capabilities remain held. It cannot present uncertified media as admitted or substitute a
legacy pipeline to populate the catalog.

The exact release packet must distinguish deferred raw startup performance from required evidence.
A raw performance failure remains an uncertified report with its original unsuccessful exit;
record it as an explicit beta.5 limitation, never as a green certification. Missing samples or any
non-deferred failure still hold release. The accepted scope decision does not qualify the existing
synthetic diagnostics as shipping-browser, codec, restart or physical-device acceptance.

**Parallel improvements:** #1040 can improve trustworthy progress on the same workflow states;
#1050 should measure the actual full Android job and pursue its existing 15-minute target without
reducing ABI, signing, alignment or correctness coverage. Neither visual delight nor build speed
replaces the required correctness rows. #970 Web parity foundations can start independently.

## beta.6 — Household filler release

- **Exercise the automatic pipeline — #741.** Prepare the measured reserve with the shipping
  derivative recipe and deterministic duplicate, language, and suitability checks. Use the
  configured model to describe clips, not to decide readiness. Record exact input/output hashes,
  deterministic outcomes, model/prompt identity for metadata, holds, and reasons. Do not admit both
  members of a duplicate family merely to reach a quota or add a parallel manual review application.
- **Exercise real sources — #1371/#1204.** Use Archive.org and operator-authorized YouTube content,
  preserve friendly source and provenance metadata, and prove the shipping acquisition path rather
  than substituting copied fixtures for the installed journey.
- **Prove source to air.** Run the pipeline-produced outputs through preparation and enrichment, publish them
  through the sole Library/admission path, attach them to a real Channel, and observe them in an
  eligible break. Deterministic rejection or an unavailable required media gate keeps a clip out;
  missing optional descriptive metadata does not.
- **Prove the two release clients.** Verify preview and playback on the shipping Web build and one
  explicitly named Android TV emulator. Record exact server/client/target identities and any known
  limitations; physical Shield review is not beta.6 release authority.
- **Cut a recoverable release.** Produce one privacy-safe GO/HOLD report with artifact digests,
  installed-client evidence, deployment steps and rollback. Tag only the exact candidate that passed.

**Exit:** exact pipeline-produced output identities from real supported sources are traceable from
acquisition through a real break and representative outputs play on Web and the Android TV emulator;
deterministic holds and rejections are explained; the candidate's build, evidence and rollback are recorded.
The maintainer performs one release-level spot check, not clip-by-clip approval. General claims about
all languages, all source categories or independently certified model accuracy remain outside beta.6.

## beta.7 — Stability and bug fixes

Scope comes from the 2026-09-24 production triage against beta.6, which diagnosed each issue below
read-only and recorded its evidence, root cause and verification in the issue. Fix causes, not symptoms,
and prove each fix on the household install, not only in tests.

- **Filler reaches breaks (release blockers).** Resolve empty-country sources to the installation
  geography during enrichment so a home country no longer filters every break empty (#1391). Repair
  legacy pipeline rows missing the screen record, and apply backoff when readiness commit fails, so
  the queue drains (#1392). Then #1393 (split-review false conflict), #1394 (acquisition estimate and
  storage reservation), #1395 (artifacts stuck in repair).
- **Guide latency.** Keep the previous window visible while the next loads (#1396). Take TMDB artwork
  out of the request path and fix arrangement-cache misses (#1397). Bound `diagnostic_events` and
  relieve SQLite connection contention (#1398). Measure click-to-content in the browser before and
  after.
- **TV playback.** Report player errors to the server and recover automatically (#1400); fix the
  episode-boundary timestamp hole and hardware-decode fallback order (#1401).
- **Local AI calls.** Replace the fixed 120s timeout and keep the failure cause (#1402); keep the
  cached prompt prefix stable and bound filler JSON calls (#1403). Server launch flags (parallel slots,
  cache reuse, speculative decoding) live in the homelab configuration, not this repository.
- **Operability.** Log hygiene (#1399), metrics authentication (#1408), daily tuner rescan (#1407).
- **Queue and usability.** Fix the Queue defects (#1404), then redefine the page as Requests once the
  maintainer settles the brief's open questions (#1405). Finish the usability audit and ship its top
  improvements (#1406), along with #1040. Fix the Emby login scheme bug (#688).

**Exit:** on the household install, filler airs in real breaks on every channel with an eligible pool
and the acquisition queue advances; Guide window changes show no blank grid; a forced TV player error
recovers without a manual Retry and appears in server diagnostics; no LLM call fails on the client
timeout under normal load; every beta.7 issue is closed or explicitly moved with a reason.

## beta.8 — General filler certification and sustained use

- **Finish source and truth authority.** Reuse the delivered corpus and review tooling while closing
  challenged truth (#1085), replacement/exposure authority (#1089), clean controls (#1011), and the
  remaining source-suitability work. Changed, unavailable, exposed or unsupported evidence does not
  qualify a new run.
- **Certify general unattended admission.** Close the applicable structure and automatic-split
  program (#952/#1111, #959/#961/#962/#963/#1069), complete-source spoken, written and visual safety
  (#908/#909/#951), audience/suitability authority (#1109/#1019/#1086), post-screen enrichment
  (#946/#1110), and the admission boundary (#947). #548/#549/#555 own the combined replayable
  evidence, abstention behavior and shadow qualification. The exact beta.6 cohort is a regression
  input, not a substitute for this envelope.
- **Preserve the household interaction model.** Routine content continues automatically; only typed
  exceptions ask for attention. Keep provenance and rights metadata inspectable without restoring a
  licensing approval chore for home use.

- **Complete raw startup performance — #1037/#1097.** Meet the original prepared raw MPEG-TS p95
  targets below 100 ms to first transport byte and 500 ms to first decoded frame on the exact
  candidate and declared hardware/profile. Reuse retained beta.5 failures and pursue a bounded,
  sample-correct design if needed; preserve media, lifecycle, capacity and cleanup requirements.

- **Maintenance and repeated curation — #498/#1104.** For all five journeys, exercise baseline,
  sparse/missing Library, failed acquisition, restart, new arrivals and at least three controlled
  re-curation cycles with a pinned clock. Preserve keep/never, scheduled items, approved Policy,
  Channel identity and paused/detached states. An unchanged Channel is a legitimate outcome.
- **Measured discovery improvement — #497.** Add inspectable exposure memory without treating
  rejection, inactivity or playback stops as inferred taste. Separate relevance and explicit
  preference fidelity from novelty; qualify against the existing repeated-release evidence.
- **Coverage-driven filler — #749.** Use actual Channel/break gaps to propose bounded acquisition
  through the certified beta.8 authority. Never turn a gap into an automatic download or admission
  shortcut.
- **Finish shared Web parity — #970.** Deliver remaining P6/P7 route cohorts and P8 retirement
  through existing visual, authorization, form, responsive and accessibility gates. Delete replaced
  surface implementations with their accepted replacements. Device evidence from one Shield does
  not establish iOS, Android-touch or Apple TV product readiness.
- **Close integrated household acceptance — #1104.** Bind the beta.5 readiness/capacity profile,
  beta.6 exact-content evidence, beta.8 general certificates, repeated-curation results and exact
  installed clients into one go/hold packet. Predeclare trial duration and any missing
  burden/freshness thresholds before runs;
  obtain maintainer acceptance of the exact build and supported envelope.

**Exit:** all #1104 rows have applicable evidence and explicit acceptance; ordinary maintenance
and repeated use preserve intent and resources; the promised Web migration is complete; unsupported
platforms/categories remain identified. Supporting work such as #1061 streaming presentation and
#935 certification-draft assistance may ship when their own contracts pass.

## Recognition improvement over these releases

Use #549/#555/#787, #1085/#1086 and the source/holdout owners as one evidence loop:

1. Preserve disagreements and failures as development cases with exact source and context.
2. Obtain independent truth/adjudication; proposals and model agreement alone are not truth.
3. Keep development/calibration cases separate from untouched held-out source families and exposure
   records. Rebuild unavailable or burned evidence before claiming a new comparison.
4. Compare candidates per task/category: missed hazards, false approvals/rejections, boundary/role
   errors, abstention/coverage, human-review burden, latency and cost. Apply existing fixed gates;
   do not replace them with one favorable average accuracy number.
5. Promote only a versioned route/model/profile that passes the full applicable regression and
   shadow criteria. Keep unsupported material held, and preserve re-evaluation/rollback authority.

Beta.6 contributes exact pipeline-produced regression cases but makes no general recognition claim. Beta.7
qualifies the supported production envelope and uses observed errors and expanded independent truth
to improve it. The three-pillar program #856 remains
independent: no online weight updates or implicit household taste inference. Stock-model evidence
must establish a repeatable gap before the #828/#831–#837 custom-model release program is justified.

## Common release checklist and execution

For each candidate, bind commit, image/artifact digests, configured provider/model, corpus/scorer/
prompt/tool versions, configuration, hardware and client versions, commands, denominators and
results. Public summaries exclude private household prompts/titles/paths, credentials, signed URLs
and private media/legal artifacts; retain sensitive evidence privately. Run affected local gates and the full applicable protected integration/release gates;
retain source/notice/SBOM evidence and existing signing/version/ABI/alignment checks. Follow the
protected Android promotion path; a CI artifact is not proof of installation or Play publication.

Record current client pairing/playback/Guide/Surf/recovery and actual Linux Docker discovery for
the proposed build. Reuse #688's first-login/offline evidence and #661's redistribution requirements.
No release is inferred from the fact that earlier betas were published. Record the operational
rollback/recovery method under the existing distribution contract; do not reintroduce superseded
cross-channel pairing-preservation or Compose fallback requirements from #727.

One delivery owner integrates each PR. Start reference fixtures, isolated approval fixes, corpus
preparation and Web parity on disjoint seams; share one owner for scorer/outlook DTO changes and
one for admission/publication authority. Review frozen dependent patches early and merge in actual
base order. Use #1116's retained-work dispositions before recovering local work; a protected tree
or old branch is neither a missing implementation nor authority to overwrite its owner.

This roadmap authorizes planning and issue organization. It does not itself execute provider spend,
media acquisition, household trials, deployments, tags, stores or releases. At execution time use
existing session authority and the exact applicable run/profile/budget; request only genuinely
missing decisions. Never run `make smoke*` from an agent session.

## Issue reconciliation and complete allocation

The table preserves the 2026-09-09 complete-allocation snapshot and records the 2026-09-20 release
cut. Closed work keeps the release in which it contributed; open general-certification work moves to
beta.8. Beta.6 has three open owners: #1371 for the Monday cut, #1204 for integration evidence, and
#741 for the automated real-content cohort. A target is not a claim that code is absent or that an open
parent can close when only one child ships. Verify remaining clauses against current main and retain
original assignees and acceptance criteria.

- Track #1162 before beta.5: Dependabot alerts 40/41 affect locked `image-size@1.2.1` through
  `metro@0.87.0`; establish the actual input/consumer exposure and a compatible remedy. Earlier
  dependency patches #1154 cover different package families.
- Keep #688 open for its remaining homelab acceptance; its scheme/verifier code exists in
  `internal/library/auth.go`, `internal/library/client_test.go` and `internal/people/auth/auth_test.go`.
- Keep #955 open: `internal/api/fillerpullapproval.go` still starts ingestion before persisting the
  decision and explicitly tracks concurrent atomicity there. #1142 protects a different boundary.
- Keep #1098 open: general theme matching still credits any matching term, while general era
  scoring measures decade spread. #1151's named-membership/unknown-episode repairs do not satisfy
  all of this issue's counterexamples (`internal/proposals/suggest/score.go`, Proposal review UI).
- Keep #1097/#1037 open for their remaining convergence and declared-profile evidence; current
  planner classes and `TestPlannerPublicSeamScalesOneHundredChannelPriorityAndPreemption` are
  reusable implementation evidence, not the complete qualification result.
- Reconcile #727 as superseded by #970's accepted single-device adoption/retirement contract,
  recorded in the shared-client plan, completeness ledger and platform inventory. Retain those
  historical references; do not restart the old Compose-versus-React-Native decision.
- Keep #970 open for remaining Web/shared-client migration and each new artifact's acceptance.
  The old issue text about a shipping Kotlin app is historical, not the current architecture.
- #1105 remains the cross-release map; #1104 owns final integrated acceptance. #856 retains the
  wider model program. No training, new provider or additional platform is an unconditional gate
  for these three betas. #1020/#966 become release work only after a measured gap requires them;
  #495's context contract and optional refactors remain separately scoped.

| Issue | Existing owner / required outcome | Target |
| --- | --- | --- |
| [#1371](https://github.com/loomarr/loomarr/issues/1371) | Ship the narrowed household Filler beta.6 by 2026-09-21 | beta.6 |
| [#1204](https://github.com/loomarr/loomarr/issues/1204) | Integrate and record the exact beta.6 source-to-air release evidence | beta.6 |
| [#1162](https://github.com/loomarr/loomarr/issues/1162) | Resolve image-size parser advisories in the Metro dependency graph | beta.5 |
| [#1103](https://github.com/loomarr/loomarr/issues/1103) | Define and exercise five reference Channel journeys | beta.5 |
| [#1098](https://github.com/loomarr/loomarr/issues/1098) | Make Proposal theme and era scores reflect the requested Intent | beta.5 |
| [#1068](https://github.com/loomarr/loomarr/issues/1068) | Show a calm Channel outlook for launch readiness, repeat runway, and serendipity | beta.5 |
| [#1044](https://github.com/loomarr/loomarr/issues/1044) | Partially understood Intent produces a confident Proposal instead of asking for clarification | beta.5 |
| [#1015](https://github.com/loomarr/loomarr/issues/1015) | Add a local pre-release gate for channel-generation quality and latency | beta.5 |
| [#494](https://github.com/loomarr/loomarr/issues/494) | Preserve candidate relevance and enrich grounded retrieval evidence | beta.5 |
| [#1097](https://github.com/loomarr/loomarr/issues/1097) | Make prepared readiness converge across 50–100 channels | beta.5; support raw startup performance beta.8 |
| [#1037](https://github.com/loomarr/loomarr/issues/1037) | Certify many-channel playout capacity and channel-surf churn | beta.5; raw startup performance beta.8 |
| [#955](https://github.com/loomarr/loomarr/issues/955) | Make filler pull approval atomically idempotent | beta.5 |
| [#688](https://github.com/loomarr/loomarr/issues/688) | fix(auth): Emby successful login fails when client scheme is missing | beta.5 |
| [#661](https://github.com/loomarr/loomarr/issues/661) | Complete binary source, notice and distribution evidence | beta.5 |
| [#1050](https://github.com/loomarr/loomarr/issues/1050) | perf(android): reduce React Native Play AAB CI build time | beta.5 |
| [#1040](https://github.com/loomarr/loomarr/issues/1040) | Make channel-generation progress calm, trustworthy, and delightful | beta.5 |
| [#1113](https://github.com/loomarr/loomarr/issues/1113) | Add exact NPS video corpus source authority | beta.6 |
| [#1112](https://github.com/loomarr/loomarr/issues/1112) | Overhaul filler UX around one source-to-air lifecycle | beta.6 |
| [#1111](https://github.com/loomarr/loomarr/issues/1111) | Certify compilation identification and automatic split boundaries | beta.8 |
| [#1110](https://github.com/loomarr/loomarr/issues/1110) | Add evidence-grounded filler entity and campaign enrichment | beta.8 |
| [#1109](https://github.com/loomarr/loomarr/issues/1109) | Build source-level filler suitability and audience authority | beta.8 |
| [#1108](https://github.com/loomarr/loomarr/issues/1108) | Bridge qualified filler corpus into temporal holdout replacement planning | beta.6 |
| [#1106](https://github.com/loomarr/loomarr/issues/1106) | Add exact Blender Open Movie corpus source authority | beta.6 |
| [#1102](https://github.com/loomarr/loomarr/issues/1102) | Add exact USGS corpus source authority | beta.6 |
| [#1100](https://github.com/loomarr/loomarr/issues/1100) | Preflight expected soundtrack before replacement-corpus download | beta.6 |
| [#1093](https://github.com/loomarr/loomarr/issues/1093) | Bind development rights review to quarantine disposition | beta.6 |
| [#1089](https://github.com/loomarr/loomarr/issues/1089) | Acquire unexposed truth sources for the replacement filler holdout | beta.8 |
| [#1086](https://github.com/loomarr/loomarr/issues/1086) | Certify multimodal broadcast-suitability recall before filler admission | beta.8 |
| [#1085](https://github.com/loomarr/loomarr/issues/1085) | Add targeted adjudication authority for challenged filler anchors | beta.8 |
| [#1079](https://github.com/loomarr/loomarr/issues/1079) | Add measured transition-class authority to the temporal-structure holdout | beta.6 |
| [#1070](https://github.com/loomarr/loomarr/issues/1070) | Make the direct-video structure protocol portable to Gemini reasoning routes | beta.6 |
| [#1069](https://github.com/loomarr/loomarr/issues/1069) | Separate compilation disposition from final child-role authority | beta.8 |
| [#1019](https://github.com/loomarr/loomarr/issues/1019) | Filler: make Airworthiness audience-aware across violence and other suitability flags | beta.8 |
| [#1011](https://github.com/loomarr/loomarr/issues/1011) | Filler: build and certify the visual clean-control cohort | beta.8 |
| [#995](https://github.com/loomarr/loomarr/issues/995) | Filler: bridge approved media into visual-corpus nominations | beta.6 |
| [#993](https://github.com/loomarr/loomarr/issues/993) | Filler: add a Met Museum corpus inventory lane and private materializer | beta.6 |
| [#965](https://github.com/loomarr/loomarr/issues/965) | Historical Filler workflow plan; current lifecycle authority is #1112 | Superseded by #1112 |
| [#963](https://github.com/loomarr/loomarr/issues/963) | Certify complete-coverage structure assessment for long compilation reels | beta.8 |
| [#962](https://github.com/loomarr/loomarr/issues/962) | Bind structure certification to the production media profile and source envelope | beta.8 |
| [#961](https://github.com/loomarr/loomarr/issues/961) | Run certified independent structure assessments in production shadow | beta.8 |
| [#960](https://github.com/loomarr/loomarr/issues/960) | Record OpenRouter media over-reservation charges honestly | beta.6 |
| [#959](https://github.com/loomarr/loomarr/issues/959) | Certify conservative multi-signal compilation decisions | beta.8 |
| [#952](https://github.com/loomarr/loomarr/issues/952) | Certify commercial-compilation identification and segmentation | beta.8 |
| [#951](https://github.com/loomarr/loomarr/issues/951) | Certify complete-source visual sensitive-content safety for filler | beta.8 |
| [#947](https://github.com/loomarr/loomarr/issues/947) | Apply certified filler screens and enrichment at the admission boundary | beta.8 |
| [#946](https://github.com/loomarr/loomarr/issues/946) | Add post-screen multimodal entity and taxonomy enrichment for filler | beta.8 |
| [#945](https://github.com/loomarr/loomarr/issues/945) | Finish intentional, playback-ready, deeply enriched filler ingestion | beta.8 |
| [#932](https://github.com/loomarr/loomarr/issues/932) | Assemble spoken-safety cohorts into one reviewable certification draft | beta.6 |
| [#930](https://github.com/loomarr/loomarr/issues/930) | Prepare VCTK clean controls for spoken-safety certification | beta.6 |
| [#909](https://github.com/loomarr/loomarr/issues/909) | Certify full-duration written-text safety for filler | beta.8 |
| [#908](https://github.com/loomarr/loomarr/issues/908) | Certify complete-source spoken-language safety for filler | beta.8 |
| [#899](https://github.com/loomarr/loomarr/issues/899) | Build a source-diverse 36-case temporal-structure holdout | beta.6 |
| [#870](https://github.com/loomarr/loomarr/issues/870) | Separate filler media integrity from presentation and suitability defects | beta.8 |
| [#865](https://github.com/loomarr/loomarr/issues/865) | Add a separate airworthiness gate for filler content | beta.8 |
| [#787](https://github.com/loomarr/loomarr/issues/787) | Build model-led labeling and sampled calibration for the 300-case filler corpus | beta.8 |
| [#741](https://github.com/loomarr/loomarr/issues/741) | Build the 32-clip production-ready filler reference cohort | beta.6 |
| [#555](https://github.com/loomarr/loomarr/issues/555) | Run the bounded OpenRouter bakeoff and shadow-certify filler automation | beta.8 |
| [#549](https://github.com/loomarr/loomarr/issues/549) | Build a versioned filler certification corpus and replayable evaluator (certification pending) | beta.8 |
| [#548](https://github.com/loomarr/loomarr/issues/548) | Certify automatic filler admission with evidence, abstention, and exception-only UX | beta.8 |
| [#1104](https://github.com/loomarr/loomarr/issues/1104) | Record integrated household-journey qualification and acceptance | beta.8 |
| [#1061](https://github.com/loomarr/loomarr/issues/1061) | Stream Catalog-grounded titles while a Proposal Job is running | beta.8 |
| [#970](https://github.com/loomarr/loomarr/issues/970) | refactor(clients): complete Shield and Web shared-design-system migration | beta.8 |
| [#749](https://github.com/loomarr/loomarr/issues/749) | Acquire filler against Channel coverage gaps | beta.8 |
| [#498](https://github.com/loomarr/loomarr/issues/498) | Measure discovery quality in production without inferring taste | beta.8 |
| [#497](https://github.com/loomarr/loomarr/issues/497) | Remember recommendation exposure to prevent repetitive discovery | beta.8 |
| [#935](https://github.com/loomarr/loomarr/issues/935) | Automate independent model review of spoken-safety certification drafts | beta.8 |
| [#1020](https://github.com/loomarr/loomarr/issues/1020) | Prefer direct filesystem sources for internal playout when media is locally mounted | Later / conditional |
| [#966](https://github.com/loomarr/loomarr/issues/966) | Normalize local NFO and optional metadata-provider evidence for AI retrieval | Later / conditional |
| [#907](https://github.com/loomarr/loomarr/issues/907) | Prototype Apple SCA capability for source-level filler screening | Later / conditional |
| [#837](https://github.com/loomarr/loomarr/issues/837) | Add the curated planner-model install, update, rollback, and offline UX | Later / conditional |
| [#836](https://github.com/loomarr/loomarr/issues/836) | Verify planner-model compatibility and integrity before activation | Later / conditional |
| [#835](https://github.com/loomarr/loomarr/issues/835) | Publish immutable planner-model releases with reproducible provenance | Later / conditional |
| [#834](https://github.com/loomarr/loomarr/issues/834) | Merge, quantize, package, and certify the selected planner model | Later / conditional |
| [#832](https://github.com/loomarr/loomarr/issues/832) | Build a privacy-safe corpus of reviewed Loomarr tool-use traces | Later / conditional |
| [#831](https://github.com/loomarr/loomarr/issues/831) | Benchmark stock local planner models and select at most two finalists | Later / conditional |
| [#828](https://github.com/loomarr/loomarr/issues/828) | Evaluate and distribute a Loomarr-specific local planner model | Later / conditional |
| [#779](https://github.com/loomarr/loomarr/issues/779) | Modularize the authoritative design record and archive shipped plans | Later / conditional |
| [#777](https://github.com/loomarr/loomarr/issues/777) | Split the high-churn filler vertical into cohesive source files | Later / conditional |
| [#495](https://github.com/loomarr/loomarr/issues/495) | Curate new and existing channels from explicit ambient context | Later / conditional |
| [#1105](https://github.com/loomarr/loomarr/issues/1105) | Roadmap: complete and qualify the household Channel and filler experience | Cross-release program |
| [#856](https://github.com/loomarr/loomarr/issues/856) | Track the three-pillar Loomarr AI model program | Cross-release program |
| [#727](https://github.com/loomarr/loomarr/issues/727) | decision(clients): record the native vertical-slice adoption outcome | Superseded decision |

## Review scope

This plan combines live GitHub release/issue/milestone snapshots, accepted commits since beta.4,
current phase/design/release documents, and targeted code/test inspection. Two bounded Terra readers
returned partial code-evidence reports at their work cutoffs; a Luna reader inventoried the other
43 issue contracts. The supervisor checked the critical score, pull-approval, auth, prepared-planner
and client-retirement seams directly. This is a release-roadmap review, not a fresh exhaustive audit
of every accepted implementation or a new runtime/corpus certification result.
