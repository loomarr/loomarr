import {
  getChannelGuideMockHandler,
  getChannelPlayUrlMockHandler,
  getChannelSubtitlesMockHandler,
  getChannelsNowNextMockHandler,
  getChannelTimelineMockHandler,
  getChannelTracksMockHandler,
  getChannelUpcomingMockHandler,
  getDeviceListMockHandler,
  getFillerDefectReportMockHandler,
  getFillerIncomingMockHandler,
  getFillerPoolMockHandler,
  getFillerReadinessMockHandler,
  getFillerWatchMockHandler,
  getGetChannelMockHandler,
  getGetChannelWatermarkOptionsMockHandler,
  getGetCurrentHealthMockHandler,
  getGetDiagnosticVerboseCaptureMockHandler,
  getGuideHighlightsMockHandler,
  getHouseholdMockHandler,
  getHouseholdViewingMockHandler,
  getJobsListMockHandler,
  getLibraryStatusMockHandler,
  getListActivityMockHandler,
  getListChannelIdeasMockHandler,
  getListChannelsMockHandler,
  getListDocsMockHandler,
  getListFillerMockHandler,
  getListFillerProvidersMockHandler,
  getListFillerPullsMockHandler,
  getListFillerSourcesMockHandler,
  getListInvitationsMockHandler,
  getListLibraryFacetsMockHandler,
  getListLibraryGenresMockHandler,
  getListLibraryItemsMockHandler,
  getListLibraryNeedsMockHandler,
  getListProposalJobsMockHandler,
  getListProposalsMockHandler,
  getListStartupReportsMockHandler,
  getListTaxonomyMockHandler,
  getListTitlesMockHandler,
  getListUsersMockHandler,
  getMyChannelsMockHandler,
  getNotificationProvidersListMockHandler,
  getNotificationProviderTypesListMockHandler,
  getPreviewChannelPodsMockHandler,
  getRecordChannelTuneMockHandler,
  getSearchLibraryPeopleMockHandler,
  getSettingsListMockHandler,
  getSetupStateMockHandler,
  getSetupStatusMockHandler,
  getSystemBackupsListMockHandler,
  getSystemEncryptionStatusMockHandler,
  getSystemLlmDiscoverMockHandler,
  getSystemLlmStatusMockHandler,
  getSystemRestartCostMockHandler,
  getSystemServicesMockHandler,
  getSystemVersionMockHandler,
} from "@loomarr/api/msw";
import { HttpResponse, http, type RequestHandler } from "msw";
import { channel } from "../fixtures/channels";
import { fillerProviders } from "../fixtures/filler";
import { libraryStatus } from "../fixtures/library";

// appHandlers — the shared baseline for tests that mount the REAL route tree.
//
// ⚠ This exists because route-level tests fetch whatever the landed screen needs, and that is not
// a list anyone can hold in their head. Before V53e each of them answered the whole surface with a
// catch-all (`json({}, 200)` / `json({})`), so every screen rendered against empty objects — and
// the tests passed, because an empty object is a perfectly good answer to a question nobody
// checked. `test/app-router`, `test/reachability`, `test/settings`, `test/wizard-router`,
// `test/filler`, `test/guide-page`, `test/help` and `test/users` all did this.
//
// ⚠ EVERY response here is EMPTY-BUT-VALID, and that is deliberate: these are the "this screen
// renders at all" reads, not the data any assertion depends on. A test that cares about content
// overrides the one endpoint it asserts on and leaves the rest of the baseline alone.
//
// ⚠⚠ SPREAD IT LAST — `server.use(myOverride, ...appHandlers())`, NOT the other way round.
// MSW resolves the FIRST matching handler in its list, and `server.use()` PREPENDS its arguments
// to that list. So "the most recently registered handler wins" is true across separate `use()`
// CALLS and exactly backwards WITHIN one: spread the baseline first and its empty response sits
// in front of the override, which then never fires.
//
// This is not theoretical and it is not loud. `test/help` overrode `/v1/docs` with two pages,
// got `{ docs: [] }` from the baseline instead, and failed as five 5-SECOND TIMEOUTS with no
// unhandled-request error — the guard cannot help here, because the request WAS handled, just by
// the wrong handler. Silent-empty is the precise failure mode this whole layer exists to remove,
// so the ordering is load-bearing. `test/app-router` never hit it only because everything it adds
// (`/v1/auth/me`, login) is absent from the list below.
//
// ⚠ It is a HAND-MAINTAINED LIST, which is the drift class this repo tracks in three other places.
// It cannot be generated, because "which endpoints does the app fetch on route X" is a property of
// the components, not the spec. What keeps it honest is the unhandled-request guard in `./server`:
// add a screen that fetches something new and the test fails BY NAME rather than silently getting
// an empty object. That is the opposite failure mode from the catch-all this replaces — loud and
// specific, instead of silent and plausible.
const appHandlers = (): RequestHandler[] => [
  // ⚠ `/v1/setup/state` is fetched by the ROOT route on every render — the first thing the app
  // asks and the one the old catch-all most reliably answered with `{}`, which reads as
  // "not bootstrapped, no SSO, no dev login" whether or not that was true.
  // Not a demo site (#2268): the shell reads this too, and a test that wants the tour says so.
  getSetupStateMockHandler({
    bootstrapped: true,
    devLogin: false,
    sso: false,
    demo: { enabled: false, username: "", password: "" },
  }),
  // AppShell reads this once for every authenticated route. `dev` is the honest baseline for a
  // test bundle; tests that exercise release/dirty presentation override the generated handler.
  getSystemVersionMockHandler({ version: "dev", ready: true }),
  // The Library nav badge (#2151 step 11b): AppShell reads the library status for an admin on
  // every authenticated route. Caught up, nothing needs you.
  getLibraryStatusMockHandler(libraryStatus()),
  getGetCurrentHealthMockHandler({
    generationId: "startup-test",
    generation: 1,
    version: "dev",
    processStartedAt: 1,
    generationStartedAt: 1,
    updatedAt: 2,
    state: "healthy",
    checks: [],
  }),
  getListStartupReportsMockHandler({
    current: {
      id: "startup-test",
      generation: 1,
      version: "dev",
      processStartedAt: 1,
      generationStartedAt: 1,
      generationEndedAt: 2,
      durationMillis: 1,
      state: "ready",
      checks: [],
    },
    items: [],
  }),
  getSetupStatusMockHandler({ checks: [] }),
  // Settings → Access and devices lists the operator's paired devices on mount (§11, Shield P1). Empty is
  // the honest default: a test that cares about devices overrides this, and every other test that
  // merely renders the page gets the "no devices yet" state rather than an unhandled request.
  getDeviceListMockHandler({ devices: [] }),
  getSystemEncryptionStatusMockHandler({
    enabled: true,
    installationKeyFingerprint: "sha256:test-installation-key",
    dataKeyCount: 1,
  }),
  getListChannelsMockHandler({ channels: [] }),
  // What's on now and next everywhere: the channel page's header line and Watch's tuner read it.
  // ⚠ Ahead of the by-id read below: `/v1/channels/:id` also matches `/v1/channels/now-next`, and
  // the first match answers.
  getChannelsNowNextMockHandler({ channels: [] }),
  // A single channel read &mdash; the channel-detail routes fetch this by id.
  getGetChannelMockHandler(channel()),
  // ⚠ The WATCH surface's reads, and they belong in the SHARED set because opening a channel
  // now lands on Watch and tunes in on mount (§9.1 V54). Every route-level test that renders a
  // channel therefore mounts the player, so leaving these per-test would make the shared set
  // incomplete for the app's default landing screen — an unhandled request is a loud MSW error,
  // which is the failure this file's own note prefers over a silent catch-all.
  //
  // Deliberately empty/inert payloads: these exist so the player MOUNTS without an unhandled
  // request, not to make it play. A test that cares about tracks or the timeline stubs its own.
  getChannelTracksMockHandler({ audio: [], subtitles: [] }),
  // The subtitles beside the stream: a programme with none, so the menu is Off alone.
  getChannelSubtitlesMockHandler({ cues: [], pending: false, tracks: [] }),
  getChannelTimelineMockHandler({ serverNowMs: Date.UTC(2026, 0, 1), airings: [] }),
  // What the channel and Library routes' loaders read, so opening one is not an unhandled request.
  getChannelUpcomingMockHandler({ upcoming: [] }),
  getPreviewChannelPodsMockHandler({ entries: [], totalMs: 0, matchLevel: "exact" }),
  getListLibraryNeedsMockHandler({ needs: [], orders: [], problems: [] }),
  getListLibraryItemsMockHandler({ items: [], total: 0 }),
  // The wall's genre filter reads its choices once per tab.
  getListLibraryGenresMockHandler({ genres: [] }),
  // And the other filters' choices; people are asked for only as someone searches.
  getListLibraryFacetsMockHandler({ studios: [], audio: [], subtitles: [], hdr: [], uhd: 0, hdrAny: 0 }),
  getSearchLibraryPeopleMockHandler({ people: [] }),
  getChannelPlayUrlMockHandler({
    url: "",
    relativeUrl: "",
    stillUrl: "",
    relativeStillUrl: "",
    expiresAt: "2026-01-01T00:00:00Z",
    serverTimeMs: Date.UTC(2026, 0, 1),
  }),
  getListTitlesMockHandler({ titles: [] }),
  getListProposalJobsMockHandler({ journeys: [] }),
  getListProposalsMockHandler({ proposals: [] }),
  // Requests counts pending pulls alongside proposals (#1404), so every mount of /requests asks.
  getListFillerPullsMockHandler({ pulls: [], total: 0 }),
  getListUsersMockHandler({ users: [] }),
  getListInvitationsMockHandler({ invitations: [] }),
  getSettingsListMockHandler({ settings: [], features: {} }),
  getNotificationProviderTypesListMockHandler({ providers: [] }),
  getNotificationProvidersListMockHandler({ providers: [] }),
  // ⚠ `total` is REQUIRED since §10 V51d added paging. This line and that field arrived in two
  // different PRs (#214 added the handler, #203 added the field); each was green against the main
  // it branched from, and together they did not typecheck — main went red on the second merge.
  // The generated client is the coupling, and neither diff mentions the other's file.
  getListFillerMockHandler({ clips: [], total: 0 }),
  getListFillerSourcesMockHandler({ sources: [], total: 0 }),
  // ⚠ The one list that is not empty: the Sources page draws nothing for a provider it has not been
  // told about, so a route test that landed on it would otherwise find no add form to look for.
  getListFillerProvidersMockHandler({ providers: fillerProviders }),
  // The guide grid's window read. `fromMs`/`toMs` are required, so an empty grid still has to
  // carry a coherent window rather than `{}`.
  getChannelGuideMockHandler({ channels: [], fromMs: 0, toMs: 0 }),
  // Home's Watching now and Tonight, read once the guide has a channel: nobody watching, nothing
  // highlighted.
  getHouseholdMockHandler({ timeZone: "" }),
  getHouseholdViewingMockHandler({ channels: [], scope: "household", viewers: [], watching: 0 }),
  getGuideHighlightsMockHandler({ fromMs: 0, highlights: [], toMs: 0 }),
  // A member's Home reads their channel ideas even before anything is on the air: none yet.
  getListChannelIdeasMockHandler({ ideas: [] }),
  // An admin's Home strip reads both on every visit: every service answering, no restart waiting.
  getSystemServicesMockHandler({ loomarr: { name: "loomarr", ok: true }, rows: [] }),
  getSystemRestartCostMockHandler({
    available: true,
    pendingKeys: [],
    restartRequired: false,
    streamingChannels: 0,
  }),
  // The viewer's own channel lists: Watch's channels drawer reads them, and a settled tune
  // records into them (#1666).
  getMyChannelsMockHandler({ favourites: [], recent: [] }),
  getRecordChannelTuneMockHandler({ favourites: [], recent: [] }),
  getJobsListMockHandler({ jobs: [] }),
  // The Settings index's Server card reads backup gaps; no backups yet is no gap.
  getSystemBackupsListMockHandler({
    backups: [],
    dir: "/backups",
    retain: 7,
    schedule: "0 3 * * *",
    supported: true,
  }),
  getListActivityMockHandler({ activity: [] }),
  // The AI connection block reads both of these on mount, and it renders on the wizard's
  // connections step AS WELL AS on Settings → AI — so they are common surface, not one screen's
  // detail. ⚠ `local` and `reachable` are REQUIRED on the status body; a stub answering `{}`
  // (which is what every catch-all did) reads as neither, which is a coherent-looking lie.
  getSystemLlmStatusMockHandler({
    local: true,
    reachable: false,
    provider: "ollama",
    model: "",
    catalog: [],
    hosted: [],
  }),
  getSystemLlmDiscoverMockHandler({ models: [], sourceOk: true }),
  // What the Diagnostics route's loader reads.
  getGetDiagnosticVerboseCaptureMockHandler({ active: false }),
  getListDocsMockHandler({ docs: [] }),
  getFillerPoolMockHandler({ channels: [], clips: 0, breakBody: 0, eligible: 0, untagged: 0 }),
  // What the Filler routes' loaders read. Nothing incoming and no taxonomy is an empty install; the
  // coverage meter answers as a filler-less install does (501), which it renders as nothing.
  getFillerIncomingMockHandler({
    preparing: { rows: [], total: 0 },
    needsHelp: { rows: [], total: 0 },
    recentlyReady: { rows: [], total: 0 },
  } as never),
  getListTaxonomyMockHandler({
    taxa: [],
    totalClips: 0,
    taggedClips: 0,
    unclassifiedClips: 0,
    axisCoverage: [],
  }),
  http.get("*/v1/channels/:id/filler/coverage", () =>
    HttpResponse.json({ title: "Not Implemented", status: 501 }, { status: 501 }),
  ),
  getFillerWatchMockHandler({
    clips: 0,
    health: "healthy",
    preparing: 0,
    needsYou: 0,
    sourcesOn: 0,
    sourcesReady: 0,
    sourcesTotal: 0,
  }),
  getFillerReadinessMockHandler({
    ready: true,
    nextAction: "none",
    repairs: { count: 0 },
    fetch: { enabled: true, catalogClips: 0 },
    storage: {
      automatic: true,
      state: "healthy",
      totalBytes: 500 * 1024 ** 3,
      freeBytes: 200 * 1024 ** 3,
      managedBytes: 0,
      reservedBytes: 0,
      filesystemReservedBytes: 0,
      softBudgetBytes: 20 * 1024 ** 3,
      hardReserveBytes: 10 * 1024 ** 3,
      availableBytes: 20 * 1024 ** 3,
    },
    pipeline: {
      runnable: 0,
      inProgress: 0,
      scheduled: 0,
      needsDecision: 0,
      awaitingSplit: 0,
      recoverable: 0,
      ready: 0,
      complete: 0,
      rejected: 0,
      dismissed: 0,
    },
    pool: { channels: [], clips: 0, breakBody: 0, eligible: 0, untagged: 0 },
    acquisitions: [],
    unused: [],
  }),
  // The defect floor's report (#2034), read by the Manage hub's Quality row: nothing measured yet.
  getFillerDefectReportMockHandler({
    floorVersion: "floor-v3-provisional",
    clips: 0,
    unmeasured: 0,
    labelled: 0,
    verdicts: { pass: 0, fail: 0, undecided: 0, pending: 0 },
    scores: [],
    total: 0,
    rows: [],
  }),
  // The Channel info page's On-screen logo section. Options are the backend's holiday/era list; the
  // preview is a picture, not JSON, so it has no generated handler — an empty PNG that the header
  // calls undrawable keeps the section on its "nothing to draw" state.
  getGetChannelWatermarkOptionsMockHandler({
    autoCallsign: "SC",
    era: "1980s",
    eraPalette: ["red", "amber", "cyan"],
    holidays: [],
  }),
  http.get("*/v1/channels/:id/watermark/preview", () =>
    HttpResponse.arrayBuffer(new ArrayBuffer(8), {
      headers: { "Content-Type": "image/png", "X-Loomarr-Watermark-Drawable": "false" },
    }),
  ),
  // Settings → Access and devices reads an admin's Code Mode devices (#4486). The route is hidden
  // from the OpenAPI document, so there is no generated handler. None are on.
  http.get("*/v1/agents/code-mode", () => HttpResponse.json({ devices: [] })),
];

export { appHandlers };
