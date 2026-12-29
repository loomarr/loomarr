import type { ActiveRuleDTO } from "@loomarr/api/models/activeRuleDTO";
import type { CollectionsOutputBody } from "@loomarr/api/models/collectionsOutputBody";
import type { CoverageDTO } from "@loomarr/api/models/coverageDTO";
import type { ExcludedDTO } from "@loomarr/api/models/excludedDTO";
import type { IconSuggestionsOutputBody } from "@loomarr/api/models/iconSuggestionsOutputBody";
import type { LibraryRootsBody } from "@loomarr/api/models/libraryRootsBody";
import type { LibraryStatusOutputBody } from "@loomarr/api/models/libraryStatusOutputBody";
import type { ListFillerOutputBody } from "@loomarr/api/models/listFillerOutputBody";
import type { ListTaxonomyOutputBody } from "@loomarr/api/models/listTaxonomyOutputBody";
import type { LocationDTO } from "@loomarr/api/models/locationDTO";
import type { PodPoolDTO } from "@loomarr/api/models/podPoolDTO";
import type { PreviewCycleOutputBody } from "@loomarr/api/models/previewCycleOutputBody";
import type { PreviewProgrammingChangesOutputBody } from "@loomarr/api/models/previewProgrammingChangesOutputBody";
import type { PreviewProgrammingOutputBody } from "@loomarr/api/models/previewProgrammingOutputBody";
import type { ProposalJourneyDTO } from "@loomarr/api/models/proposalJourneyDTO";
import type { ScheduleTraceDTO } from "@loomarr/api/models/scheduleTraceDTO";
import type { SearchOutputBody } from "@loomarr/api/models/searchOutputBody";
import type { TimelineOutputBody } from "@loomarr/api/models/timelineOutputBody";
import type { UpcomingOutputBody } from "@loomarr/api/models/upcomingOutputBody";
import type { Vocabulary } from "@loomarr/api/models/vocabulary";
import { requestFixtures } from "@loomarr/fixtures";
import type { Page, Route } from "@playwright/test";
import { channel } from "../../src/test/fixtures/channels";
import { fillerProviders } from "../../src/test/fixtures/filler";
import { outlook } from "../../src/test/fixtures/outlook";

// How long a mocked suggestion revision runs before its replacement is stored and announced.
const REVISION_RUN_MS = 800;

// What a provider answers for the one source an address names, with the player the provider builds
// for each example.
const ARCHIVE_RESOLVED = {
  provider: "archive",
  targetType: "collection",
  canonicalId: "classic_tv_commercials",
  canonicalUrl: "https://archive.org/details/classic_tv_commercials",
  title: "Classic TV Commercials",
  itemCount: 8457,
  alreadyAdded: false,
  previewItems: [
    {
      title: "1970s station break",
      url: "https://archive.org/details/station_break_1978",
      embedUrl: "https://archive.org/embed/station_break_1978?autoplay=1",
      durationMs: 31500,
    },
    {
      title: "Local weather bumper",
      url: "https://archive.org/details/weather_bumper",
      embedUrl: "https://archive.org/embed/weather_bumper?autoplay=1",
    },
    {
      title: "Saturday morning promo",
      url: "https://archive.org/details/saturday_promo",
      embedUrl: "https://archive.org/embed/saturday_promo?autoplay=1",
    },
  ],
};

const YOUTUBE_RESOLVED = {
  provider: "youtube",
  targetType: "channel",
  canonicalId: "UC-retro-reels",
  canonicalUrl: "https://www.youtube.com/channel/UC-retro-reels/videos",
  title: "Retro Reels",
  itemCount: 24,
  alreadyAdded: false,
  previewItems: [
    {
      title: "An hour of vintage station breaks",
      url: "https://www.youtube.com/watch?v=retro-breaks",
      embedUrl: "https://www.youtube-nocookie.com/embed/retro-breaks?autoplay=1&playsinline=1",
      durationMs: 3600000,
    },
    {
      title: "Classic local commercials",
      url: "https://www.youtube.com/watch?v=local-commercials",
      embedUrl: "https://www.youtube-nocookie.com/embed/local-commercials?autoplay=1&playsinline=1",
    },
    {
      title: "Network IDs from 1982",
      url: "https://www.youtube.com/watch?v=network-ids",
      embedUrl: "https://www.youtube-nocookie.com/embed/network-ids?autoplay=1&playsinline=1",
    },
  ],
};

// Invented channel ideas for the built requests (#1785): the fixture's one live journey, renamed.
const LIVE_REQUEST_IDEAS = [
  "Lighthouse keepers and their quiet weeks",
  "Kitchen disasters from a tiny flat",
  "Robots learning to garden",
  "Long trains through snowy valleys",
  "Detectives who solve things by knitting",
  "Weekend cartoons about inventors",
  "Harbour towns in the off season",
  "Space mechanics on the night shift",
];

// What a channel's Programming and Filler sections read, empty but whole: the catch-all `{}` lacks
// their required arrays and crashed both pages. Typed against the generated models, so a contract
// change breaks this file rather than the pages quietly rendering a shape the server never sends.
const trace: ScheduleTraceDTO = {
  version: 1,
  ordering: "shuffle",
  seed: "e2e",
  windowMs: 86_400_000,
  windowIndex: 0,
  relaxations: [],
  factTotal: 0,
  recordedTotal: 0,
  truncated: false,
  facts: [],
};
const activeRule: ActiveRuleDTO = { id: "default", label: "Every day", priority: 0, matched: true };
const excluded: ExcludedDTO = { overCeiling: 0, unrated: 0, items: [] };
const pods: PodPoolDTO = { entries: [], totalMs: 0, matchLevel: "exact" };
const channelSectionBodies: [RegExp, () => unknown][] = [
  [
    /^\/v1\/channels\/[^/]+\/cycle$/,
    (): PreviewCycleOutputBody => ({
      at: "2026-10-01T20:00:00Z",
      activeRule,
      windowMs: 86_400_000,
      slots: [],
      excluded,
      trace,
      holidayEpisodes: [],
      cycle: { episodes: 0, movies: 0, series: 0, runtimeMs: 0 },
    }),
  ],
  [
    /^\/v1\/channels\/[^/]+\/programming\/preview$/,
    (): PreviewProgrammingOutputBody => ({
      at: "2026-10-01T20:00:00Z",
      activeRule,
      windowMs: 86_400_000,
      slots: [],
      pods,
      excluded,
      trace,
    }),
  ],
  [
    /^\/v1\/channels\/[^/]+\/programming\/changes$/,
    (): PreviewProgrammingChangesOutputBody => ({
      fromMs: 0,
      toMs: 0,
      compared: 0,
      count: 0,
      truncated: false,
      changes: [],
    }),
  ],
  [/^\/v1\/channels\/[^/]+\/pods$/, (): PodPoolDTO => pods],
  [/^\/v1\/channels\/[^/]+\/upcoming$/, (): UpcomingOutputBody => ({ upcoming: [] })],
  [/^\/v1\/channels\/[^/]+\/icon-suggestions$/, (): IconSuggestionsOutputBody => ({ suggestions: [] })],
  [
    /^\/v1\/channels\/[^/]+\/filler\/coverage$/,
    (): CoverageDTO => ({
      rungs: [],
      criteria: [],
      level: "exact",
      total: 0,
      geography: { country: "US", place: "" },
      // Without it the Clip kinds checklist stays disabled, waiting for the default (#2037).
      defaultRoles: ["commercial", "bumper", "station_id", "psa", "trailer", "interstitial"],
    }),
  ],
  [/^\/v1\/filler$/, (): ListFillerOutputBody => ({ clips: [], total: 0 })],
  [/^\/v1\/library\/collections$/, (): CollectionsOutputBody => ({ collections: [] })],
  [/^\/v1\/programming\/vocabulary$/, (): Vocabulary => ({ when: [], what: [], how: [] })],
  [/^\/v1\/search$/, (): SearchOutputBody => ({ candidates: [] })],
  [
    /^\/v1\/taxonomy$/,
    (): ListTaxonomyOutputBody => ({
      taxa: [],
      totalClips: 0,
      taggedClips: 0,
      unclassifiedClips: 0,
      axisCoverage: [],
    }),
  ],
];

// The media folders, answered for every walk rather than only channel detail: the wizard's
// Library step reads them, and the `{}` fallback would crash it on `roots`.
const libraryBodies: [RegExp, () => unknown][] = [
  // The wizard's Library step (#2151 decision 30): one folder found through Emby, none in use yet.
  [
    /^\/v1\/library\/roots$/,
    (): LibraryRootsBody => ({
      roots: [
        {
          path: "/media/movies",
          inUse: false,
          readable: true,
          addedByHand: false,
          checkedAt: "2026-10-01T19:55:00Z",
          foundIn: [{ authority: "emby", path: "/data/movies" }],
        },
      ],
      pathMap: [
        { authority: "emby", authorityPath: "/data/movies", localPath: "/media/movies", byHand: false },
      ],
    }),
  ],
  [
    /^\/v1\/library\/status$/,
    (): LibraryStatusOutputBody => ({
      health: "needs_folders",
      inUse: 0,
      offline: 0,
      toConfirm: 0,
      files: 0,
      headersPending: 0,
      problems: 0,
      needsYou: 0,
      channelsOff: 0,
      held: [],
      hooks: [],
      scan: {
        enabled: true,
        step: "idle",
        stepNumber: 0,
        done: 0,
        total: 0,
        paused: false,
        quiet: false,
        arrIncomplete: false,
      },
    }),
  ],
];

const requestJourneys = (liveRequests: number): ProposalJourneyDTO[] => {
  const { journeys } = requestFixtures;
  const built = Array.from({ length: liveRequests }, (_, i) => ({
    ...journeys.live,
    jobId: `job-live-${i + 1}`,
    intent: { description: LIVE_REQUEST_IDEAS[i % LIVE_REQUEST_IDEAS.length] ?? "A built channel" },
    channel: { id: `channel-built-${i + 1}`, status: "live" as const },
  }));
  return [...Object.values(journeys), ...built];
};

// A stateful stand-in for /v1, installed with Playwright route interception. It is
// deliberately NOT a second API implementation: it answers only what the wizard calls,
// and it MUTATES as the operator acts — signing in flips `me`, wiring a connection turns
// its check green — because a first-run flow that can't progress proves nothing. The
// shapes come from api/openapi.yaml; if the contract moves, these break loudly.
const ADMIN = { id: "u1", name: "Ada", role: "admin", autoApprove: true, disabled: false, quota: 0 };

const CANDIDATES = [
  { id: "u-ada", name: "Ada", isAdmin: true, disabled: false, imported: false },
  { id: "u-bo", name: "Bo", isAdmin: false, disabled: false, imported: false },
];

interface MockOptions {
  // Start signed out (the true first run) or already authenticated.
  authed?: boolean;
  // Whether the install has an owning admin (§7 GET /v1/setup/state). Defaults to
  // TRUE — most specs sign in, and an unclaimed install redirects every route to the
  // wizard. Set false to exercise the genuine first run, where /login must bounce to
  // /wizard because no credential could work yet.
  bootstrapped?: boolean;
  // Who is signed in. The approve-flow smoke runs the SAME screens as both, because
  // §7's gate is a role check and a member must be refused (§19).
  role?: "admin" | "member";
  // Seed a proposal already awaiting approval, as if a member submitted it earlier.
  // The gate's interesting case is an admin acting on SOMEONE ELSE'S work — that is the
  // only path from a proposal to spent resources (§7).
  pendingProposal?: boolean;
  // Make each submitted builder request finish as an authoritative failed Journey. This is
  // opt-in because the normal proposal/approval smoke deliberately exercises a different
  // terminal path.
  failedProposalJourney?: boolean;
  // Return a persisted, reviewable Journey for fresh-start route recovery coverage.
  proposalJourney?: boolean;
  // Return a persisted movie proposal whose visible pick belongs to a grounded
  // TMDB collection, so review can exercise the collection-choice journey.
  movieCollectionJourney?: boolean;
  // Which setup/status checks are green before the operator does anything. The two
  // REQUIRED ones default green so the flow can reach the wiring steps.
  checks?: Record<string, boolean>;
  // Expose the configured Filler shell for page-level navigation and accessibility
  // contracts. Most wizard flows intentionally leave this capability out of scope.
  fillerEnabled?: boolean;
  // Serve a guide of `guideChannels` channels of half-hour programmes around the request's
  // window, and the viewer's lists (the first two starred, the third recent), so the Guide lays
  // out rows instead of Dead air.
  guideChannels?: number;
  // Serve the invented request fixtures, one journey per milestone, and `liveRequests` more
  // channels already built, so every Requests tab has rows. With the default 6 the Done list is
  // taller than a 320 × 640 phone's panel: the length that once clipped its last rows (#1785).
  requests?: boolean;
  liveRequests?: number;
  // Serve one channel at /v1/channels/{id}, named long enough to need the whole width of a phone,
  // so its pages (Watch, Channel info, Programming, Filler, Danger zone) render their real layout.
  channelDetail?: boolean;
  // Hold the event stream open so a test can send frames (sendFrame), as the server does after
  // it stores a change. The suggestion journeys hold it too.
  eventStream?: boolean;
}

interface MockBackend {
  // Announce a stored change on the held event stream (eventStream or a suggestion journey).
  sendFrame: (type: string, payload: unknown) => void;
  // What the run recorded — the smoke asserts against these rather than re-reading UI.
  readonly state: {
    authed: boolean;
    checks: Record<string, boolean>;
    imported: string[];
    edits: Record<string, string>;
    // Titles the approval gate actually enqueued. The smoke asserts on THIS rather than
    // on the UI, because "the button looked like it worked" is exactly the failure a
    // gate test exists to catch.
    enqueued: string[];
    proposals: Array<{ id: string; status: string }>;
    // Exact bodies sent to the real proposal-submission endpoint. Recovery specs use this
    // as their outcome proof: an edit/retry must submit every intent constraint again.
    proposalJobRequests: Record<string, unknown>[];
    // Same-Job revisions remain distinct from fresh submissions so a browser test
    // can prove that editing a landed brief did not restart the journey.
    proposalRevisionRequests: Array<{ jobId: string; intent: Record<string, unknown> }>;
    movieCollectionRequests: string[][];
    // Mutation telemetry is deliberately request-level: no UI assertion can prove that a
    // failed Journey did not try a forbidden channel write before rendering its recovery.
    channelCreationRequests: Record<string, unknown>[];
    approvalRequests: string[];
    approvalEdits: Record<string, unknown>[];
    fillerFetches: string[];
    fillerSourcePatches: Array<{ id: string; body: Record<string, unknown> }>;
    fillerSourcePolicy: { mode: "defaults" | "custom" | "never"; everySeconds: number; maxPerCheck: number };
    fillerSourceItems: Array<{ sourceId: string; remoteId: string; url: string }>;
    fillerAcquisitionStatus: "queued" | "running" | "success" | "error";
    fillerResearchTests: Array<Record<string, unknown>>;
    fillerResearchStatus: {
      provider: "none" | "brave" | "searxng";
      configured: boolean;
      state: "unconfigured" | "ready" | "degraded" | "limit_reached";
      requestCount: number;
      requestLimit: number;
      lastSuccessAt?: string;
      lastFailureAt?: string;
    };
  };
}

// The location index slice the specs search and read back by id (`place` is the saved setting value).
const MOCK_LOCATIONS: LocationDTO[] = [
  {
    id: "5128581",
    label: "New York City, United States",
    country: "US",
    place: "5128581",
    city: "New York City",
  },
  {
    id: "5129061",
    label: "North Greenbush, United States",
    country: "US",
    place: "5129061",
    city: "North Greenbush",
    region: "New York",
  },
  { id: "country-US", label: "United States", country: "US" },
  { id: "2643743", label: "London, United Kingdom", country: "GB", place: "2643743", city: "London" },
];

const json = (route: Route, body: unknown, status = 200) =>
  route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });

const installMockBackend = async (page: Page, opts: MockOptions = {}): Promise<MockBackend> => {
  const state = {
    authed: opts.authed ?? false,
    bootstrapped: opts.bootstrapped ?? true,
    checks: { media_server: true, tunarr: true, ...(opts.checks ?? {}) } as Record<string, boolean>,
    imported: [] as string[],
    edits: {} as Record<string, string>,
    enqueued: [] as string[],
    proposalJobRequests: [] as Record<string, unknown>[],
    proposalRevisionRequests: [] as Array<{ jobId: string; intent: Record<string, unknown> }>,
    movieCollectionRequests: [] as string[][],
    proposalRevisions: {} as Record<
      string,
      {
        intent: Record<string, unknown>;
        previousIntent?: Record<string, unknown>;
        running: boolean;
        number: number;
      }
    >,
    channelCreationRequests: [] as Record<string, unknown>[],
    approvalRequests: [] as string[],
    approvalEdits: [] as Record<string, unknown>[],
    fillerFetches: [] as string[],
    fillerSourcePatches: [] as Array<{ id: string; body: Record<string, unknown> }>,
    fillerSourcePolicy: {
      mode: "defaults" as "defaults" | "custom" | "never",
      everySeconds: 21600,
      maxPerCheck: 10,
    },
    fillerSourceItems: [] as Array<{ sourceId: string; remoteId: string; url: string }>,
    fillerAcquisitionStatus: "queued" as "queued" | "running" | "success" | "error",
    fillerResearchTests: [] as Array<Record<string, unknown>>,
    fillerResearchStatus: {
      provider: "none" as "none" | "brave" | "searxng",
      configured: false,
      state: "unconfigured" as "unconfigured" | "ready" | "degraded" | "limit_reached",
      requestCount: 0,
      requestLimit: 100,
    },
    proposals: (opts.pendingProposal ? [{ id: "prop-1", status: "submitted" }] : []) as Array<{
      id: string;
      status: string;
    }>,
    role: opts.role ?? "admin",
  };

  // The SSE stream: the app opens it for the session's lifetime. Left hanging open and
  // silent — this suite is about the setup flow, and a closed stream would have the app
  // reconnect-looping under the snapshots.
  await page.route("**/v1/events**", (route) => route.abort());

  // The frames the mock sends, waiting for the stream to collect them.
  const pendingFrames: string[] = [];
  const frameWaiters: Array<() => void> = [];
  // Stream connections, numbered as they arrive. The newest is the app's live one: a page load
  // opens a new stream, and the request the previous page opened is dead while its handler waits.
  let newestStream = 0;
  const sendFrame = (type: string, payload: unknown) => {
    pendingFrames.push(`event: ${type}\ndata: ${JSON.stringify(payload)}\n\n`);
    for (const wake of frameWaiters.splice(0)) wake();
  };

  await page.route("**/v1/**", async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const path = url.pathname;
    const method = req.method();
    const body = () => {
      try {
        return JSON.parse(req.postData() ?? "{}") as Record<string, unknown>;
      } catch {
        return {};
      }
    };

    // --- identity ---------------------------------------------------------------
    if (path === "/v1/auth/me") {
      const me = { ...ADMIN, role: state.role, autoApprove: state.role === "admin" };
      return state.authed ? json(route, me) : json(route, { title: "Unauthorized" }, 401);
    }
    if (path === "/v1/auth/login" && method === "POST") {
      state.authed = true;
      return json(route, ADMIN);
    }
    if (path === "/v1/system/version") {
      return json(route, { version: "v0.9.3", ready: true, dirty: false });
    }
    if (path === "/v1/diagnostics/health") {
      return json(route, {
        generationId: "e2e-generation",
        generation: 1,
        version: "v0.9.3",
        processStartedAt: 1_780_000_000_000,
        generationStartedAt: 1_780_000_001_000,
        updatedAt: 1_780_000_002_000,
        nextRefreshAt: 1_780_000_062_000,
        state: "healthy",
        checks: [],
      });
    }
    if (path === "/v1/diagnostics/startup-reports") {
      const current = {
        id: "e2e-generation",
        generation: 1,
        version: "v0.9.3",
        processStartedAt: 1_780_000_000_000,
        generationStartedAt: 1_780_000_001_000,
        generationEndedAt: 1_780_000_002_000,
        durationMillis: 1_000,
        state: "ready",
        checks: [],
      };
      return json(route, { current, items: [current] });
    }
    // Unauthenticated (§7): the router guards read this BEFORE any session exists, to
    // tell an unclaimed install from a merely signed-out one.
    if (path === "/v1/setup/state") {
      return json(route, { bootstrapped: state.bootstrapped });
    }
    if (path === "/v1/setup/bootstrap" && method === "POST") {
      state.bootstrapped = true;
      return json(route, { id: ADMIN.id, name: ADMIN.name, role: ADMIN.role });
    }

    // --- the checklist the whole wizard is derived from --------------------------
    if (path === "/v1/setup/status") {
      const checks = Object.entries(state.checks).map(([name, ok]) => ({
        name,
        ok,
        hint: ok ? undefined : `${name} is not configured yet.`,
      }));
      return json(route, { checks });
    }

    // --- one-click wirings: each turns its own check green -----------------------
    if (path === "/v1/setup/livetv-connect" && method === "POST") {
      state.checks.livetv = true;
      return json(route, { ok: true });
    }
    if (path === "/v1/setup/tunarr-connect" && method === "POST") {
      state.checks.tunarr_library = true;
      return json(route, { ok: true });
    }
    // Seerr knows no arrs in this install, so the Library step fills nothing in.
    if (path === "/v1/setup/arrs-from-requester" && method === "POST") {
      return json(route, { arrs: [] });
    }

    // --- operator-facing generated credentials (§4) ------------------------------
    if (path.startsWith("/v1/settings/secrets/")) {
      return json(route, { value: "s3cr3t" });
    }

    // --- users --------------------------------------------------------------------
    if (path === "/v1/users/candidates") {
      const rows = CANDIDATES.map((c) => ({ ...c, imported: state.imported.includes(c.id) }));
      return json(route, { candidates: rows });
    }
    if (path === "/v1/users/import" && method === "POST") {
      const ids = (body().ids as string[]) ?? [];
      state.imported.push(...ids);
      return json(route, { imported: ids.length });
    }

    // --- the §7 approval gate ------------------------------------------------------
    // A proposal is created by anyone; only an ADMIN turns it into acquisitions. This
    // mock enforces the same rule the server does, so the smoke proves the UI honors a
    // real 403 rather than a hand-waved one.
    if (path === "/v1/proposals" && method === "POST") {
      if (opts.failedProposalJourney || opts.proposalJourney || opts.movieCollectionJourney) {
        const intent = body();
        const prefix = opts.failedProposalJourney ? "failed-job" : "proposal-job";
        const jobId = `${prefix}-${state.proposalJobRequests.length + 1}`;
        state.proposalJobRequests.push(intent);
        return json(route, { jobId });
      }
      const id = `prop-${state.proposals.length + 1}`;
      state.proposals.push({ id, status: "submitted" });
      return json(route, { jobId: `job-${id}` });
    }
    if (path.startsWith("/v1/proposal-jobs/") && path.endsWith("/revise") && method === "POST") {
      const jobId = path.split("/").at(-2) ?? "";
      const intent = body();
      state.proposalRevisionRequests.push({ jobId, intent });
      // The Job reads as generating, with the submitted fallback, until its run finishes. The run
      // then stores the replacement and sends its `suggestion` frame, as the worker does in
      // production, and the frame is the review's cue to read the Job again.
      const previousRevision = state.proposalRevisions[jobId];
      const revision = {
        intent,
        ...(previousRevision ? { previousIntent: previousRevision.intent } : {}),
        running: true,
        number: (previousRevision?.number ?? 0) + 1,
      };
      state.proposalRevisions[jobId] = revision;
      setTimeout(() => {
        revision.running = false;
        sendFrame("suggestion", { jobId, phase: "done", round: 0 });
      }, REVISION_RUN_MS);
      return json(route, { jobId });
    }
    if (
      opts.channelDetail &&
      /^\/v1\/channels\/[^/]+$/.test(path) &&
      path !== "/v1/channels/now-next" &&
      method === "GET"
    ) {
      // "Saturday Morning Cartoons": the 25 characters a one-line field cut at 320 px (#1785).
      return json(
        route,
        channel({ id: path.split("/").at(-1), name: "Saturday Morning Cartoons", number: 101 }),
      );
    }
    if (opts.channelDetail) {
      const body = channelSectionBodies.find(([pattern]) => pattern.test(path))?.[1];
      if (body) return json(route, body());
    }
    if (method === "GET") {
      const body = libraryBodies.find(([pattern]) => pattern.test(path))?.[1];
      if (body) return json(route, body());
    }
    if (opts.requests && path === "/v1/proposal-jobs" && method === "GET") {
      return json(route, { journeys: requestJourneys(opts.liveRequests ?? 6) });
    }
    if (path.startsWith("/v1/proposal-jobs/") && method === "GET") {
      const jobId = path.split("/").at(-1) ?? "";
      const submission = state.proposalJobRequests[Number(jobId.split("-").at(-1)) - 1];
      if (opts.failedProposalJourney && submission) {
        return json(route, {
          version: 1,
          jobId,
          milestone: "failed",
          intent: submission,
          attempts: [
            {
              version: 1,
              number: 1,
              status: "failed",
              startedAt: "2026-09-07T12:00:00Z",
              completedAt: "2026-09-07T12:00:01Z",
            },
          ],
          failure: {
            code: "no_grounded_titles",
            reason: "no_catalog_match",
            recoveryAction: "broaden_request",
            message: "No grounded titles matched this request.",
            guidance: "Broaden the request or add examples from your library.",
          },
          actions: ["edit", "retry"],
          createdAt: "2026-09-07T12:00:00Z",
          updatedAt: "2026-09-07T12:00:01Z",
        });
      }
      if (opts.movieCollectionJourney && submission) {
        return json(route, {
          version: 1,
          jobId,
          milestone: "awaiting_approval",
          intent: submission,
          attempts: [
            {
              version: 1,
              number: 1,
              status: "succeeded",
              startedAt: "2026-09-07T12:00:00Z",
              completedAt: "2026-09-07T12:00:01Z",
            },
          ],
          proposal: {
            id: `proposal-${jobId}`,
            status: "submitted",
            proposal: {
              intent: submission,
              channelName: "Wren Halloway Marathon",
              rationale: "A movie marathon built from the requested series.",
              lineup: [
                {
                  name: "Wren Halloway and the Lantern Key",
                  year: 2001,
                  mediaType: "movie",
                  tmdbId: 90000671,
                  inLibrary: true,
                  libraryItemId: "library-671",
                },
              ],
              acquisitions: [],
              alternates: [],
              scores: {
                version: 1,
                themeFit: 1,
                availabilityRatio: 1,
                eraBalance: null,
                theme: {
                  status: "supported",
                  basis: "qualifiers",
                  assessedItems: 1,
                  unknownItems: 0,
                  qualifiers: [{ term: "Wren Halloway", supportedItems: 1 }],
                },
                era: { status: "not_requested", assessedItems: 0, matchingItems: 0, unknownItems: 0 },
              },
              trace: { version: 1, surfacedTotal: 1, recordedTotal: 1, truncated: false, candidates: [] },
            },
          },
          actions: ["review", "edit"],
          createdAt: "2026-09-07T12:00:00Z",
          updatedAt: "2026-09-07T12:00:01Z",
        });
      }
      if (opts.proposalJourney && submission) {
        const revisionState = state.proposalRevisions[jobId];
        const revisionRunning = revisionState?.running ?? false;
        const replacementReady = revisionState !== undefined && !revisionRunning;
        const currentIntent = revisionState?.intent ?? submission;
        const displayedRevision = revisionState
          ? revisionRunning
            ? Math.max(0, revisionState.number - 1)
            : revisionState.number
          : 0;
        const displayedIntent =
          displayedRevision === 0
            ? submission
            : revisionRunning
              ? revisionState?.previousIntent
              : currentIntent;
        const expansion =
          typeof displayedIntent?.refineText === "string" &&
          displayedIntent.refineText.startsWith("Find 6–8 additional titles that match this brief.");
        const expansionNumber = displayedRevision;
        const replacementAcquisitions = expansion
          ? expansionNumber === 1
            ? [
                { name: "Iron Lullaby", year: 1996, mediaType: "movie", tmdbId: 90009802, inLibrary: false },
                { name: "Quiet Engines", year: 1994, mediaType: "movie", tmdbId: 90001637, inLibrary: false },
              ]
            : [
                {
                  name: "Scarlet Undertow",
                  year: 1995,
                  mediaType: "movie",
                  tmdbId: 90008963,
                  inLibrary: false,
                },
                {
                  name: "Skyward Cabinet",
                  year: 1997,
                  mediaType: "movie",
                  tmdbId: 90009772,
                  inLibrary: false,
                },
              ]
          : [
              { name: "Parallax Garden", year: 1999, mediaType: "movie", tmdbId: 90000603, inLibrary: false },
              {
                name: "Pelican Point Motel",
                year: 1997,
                mediaType: "movie",
                tmdbId: 90001701,
                inLibrary: false,
              },
            ];
        const replacementAlternates = expansion
          ? expansionNumber === 1
            ? [{ name: "Paper Alibis", year: 1994, mediaType: "movie", tmdbId: 90036955, inLibrary: false }]
            : [
                {
                  name: "The Hollow Ledger",
                  year: 1998,
                  mediaType: "movie",
                  tmdbId: 90009798,
                  inLibrary: false,
                },
              ]
          : [
              {
                name: "Lemon Tree Heist",
                year: 1997,
                mediaType: "movie",
                tmdbId: 90000754,
                inLibrary: false,
              },
            ];
        return json(route, {
          version: 1,
          jobId,
          milestone: revisionRunning ? "generating" : "awaiting_approval",
          intent: currentIntent,
          attempts: [
            {
              version: 1,
              number: 1,
              status: "succeeded",
              startedAt: "2026-09-07T12:00:00Z",
              completedAt: "2026-09-07T12:00:01Z",
            },
            ...(revisionState
              ? [
                  {
                    version: 1,
                    number: 2,
                    status: revisionRunning ? "running" : "succeeded",
                    startedAt: "2026-09-07T12:01:00Z",
                    ...(!revisionRunning ? { completedAt: "2026-09-07T12:01:01Z" } : {}),
                  },
                ]
              : []),
          ],
          proposal: {
            id:
              displayedRevision > 0 ? `proposal-${jobId}-revision-${displayedRevision}` : `proposal-${jobId}`,
            status: "submitted",
            proposal: {
              intent: displayedIntent ?? submission,
              channelName:
                displayedRevision > 0
                  ? expansion
                    ? "Expanded 90s Action"
                    : "Sci-Fi Action Mix"
                  : "Friday Night Action",
              rationale: "A focused night of high-energy 90s action movies.",
              lineup: [
                {
                  name: "The Velvet Cartographer",
                  year: 1995,
                  mediaType: "movie",
                  tmdbId: 90000949,
                  inLibrary: true,
                },
                {
                  name: "The Seventh Satellite Choir",
                  year: 1991,
                  mediaType: "movie",
                  tmdbId: 90001089,
                  inLibrary: true,
                },
              ],
              acquisitions:
                displayedRevision > 0
                  ? replacementAcquisitions
                  : [
                      {
                        name: "Pelican Point Motel",
                        year: 1997,
                        mediaType: "movie",
                        tmdbId: 90001701,
                        inLibrary: false,
                      },
                    ],
              alternates:
                displayedRevision > 0
                  ? replacementAlternates
                  : [
                      {
                        name: "Lemon Tree Heist",
                        year: 1997,
                        mediaType: "movie",
                        tmdbId: 90000754,
                        inLibrary: false,
                      },
                    ],
              scores: {
                version: 1,
                themeFit: 1,
                availabilityRatio: 1,
                eraBalance: null,
                theme: {
                  status: "supported",
                  basis: "qualifiers",
                  assessedItems: 2,
                  unknownItems: 0,
                  qualifiers: [{ term: "action", supportedItems: 2 }],
                },
                era: { status: "not_requested", assessedItems: 0, matchingItems: 0, unknownItems: 0 },
              },
              trace: { version: 1, surfacedTotal: 1, recordedTotal: 1, truncated: false, candidates: [] },
            },
          },
          actions: revisionRunning ? ["wait"] : ["review", "edit"],
          createdAt: "2026-09-07T12:00:00Z",
          updatedAt: replacementReady ? "2026-09-07T12:01:01Z" : "2026-09-07T12:00:01Z",
        });
      }
    }
    if (/^\/v1\/proposals\/[^/]+\/outlook$/.test(path) && method === "POST") {
      // This mock owns no media inventory. Return an explicit unknown assessment,
      // using the typed shared fixture, rather than the generic empty success body.
      return json(
        route,
        outlook({
          state: "uncertain",
          titles: 1,
          scheduledTitles: 0,
          unknownTitles: 1,
          programs: 0,
          seasons: 0,
          uniqueRuntimeMs: 0,
          firstRepeatMs: null,
          mix: { core: 0, adjacent: 0, discovery: 0, unknown: 1 },
        }),
      );
    }
    if (path === "/v1/search" && method === "GET") {
      return json(route, {
        candidates: [
          { name: "Parallax Garden", year: 1999, mediaType: "movie", tmdbId: 90000603, inLibrary: false },
        ],
      });
    }
    if (path === "/v1/movie-collections" && method === "GET") {
      const keys = url.searchParams.getAll("key");
      state.movieCollectionRequests.push(keys);
      return json(route, {
        complete: true,
        collections:
          opts.movieCollectionJourney && keys.includes("movie:tmdb:90000671")
            ? [
                {
                  tmdbId: 90001241,
                  name: "Wren Halloway Collection",
                  members: [
                    {
                      name: "Wren Halloway and the Lantern Key",
                      year: 2001,
                      mediaType: "movie",
                      tmdbId: 90000671,
                      inLibrary: true,
                      libraryItemId: "library-671",
                    },
                    {
                      name: "Wren Halloway and the Sunken Library",
                      year: 2002,
                      mediaType: "movie",
                      tmdbId: 90000672,
                      inLibrary: false,
                    },
                    {
                      name: "Wren Halloway and the Glass Orchard",
                      year: 2004,
                      mediaType: "movie",
                      tmdbId: 90000673,
                      inLibrary: true,
                      libraryItemId: "library-673",
                    },
                    {
                      name: "Wren Halloway and the Ember Clock",
                      year: 2005,
                      mediaType: "movie",
                      tmdbId: 90000674,
                      inLibrary: false,
                    },
                  ],
                },
              ]
            : [],
      });
    }
    if (path === "/v1/proposals" && method === "GET") {
      // Shaped as the real ProposalDTO (`proposal.intent.description`, `.rationale`,
      // `.acquisitions`) — the queue reads those exact fields, and a hand-guessed shape
      // would make this smoke pass against a proposal the app can't actually render.
      const wanted = url.searchParams.get("status");
      const rows = state.proposals
        .filter((p) => !wanted || p.status === wanted)
        .map((p) => ({
          id: p.id,
          jobId: `job-${p.id}`,
          status: p.status,
          createdBy: "grace",
          proposal: {
            intent: { description: "90s saturday morning cartoons" },
            rationale: "Kid-friendly 90s animation, all ages.",
            lineup: [{ name: "Kettle Kids", year: 1993, mediaType: "series" }],
            // One acquisition: the in-library pick needs nothing, so only the missing
            // title spends anything (§8).
            acquisitions: [{ name: "Stone Sentinels", year: 1994, mediaType: "series", tmdbId: 90012345 }],
            scores: {
              version: 1,
              themeFit: 1,
              availabilityRatio: 0.5,
              eraBalance: null,
              theme: {
                status: "supported",
                basis: "qualifiers",
                assessedItems: 2,
                unknownItems: 0,
                qualifiers: [{ term: "action", supportedItems: 2 }],
              },
              era: { status: "not_requested", assessedItems: 0, matchingItems: 0, unknownItems: 0 },
            },
          },
        }));
      return json(route, { proposals: rows });
    }
    if (path === "/v1/channels" && method === "POST") {
      state.channelCreationRequests.push(body());
      if (state.role !== "admin") {
        return json(route, { title: "Forbidden", detail: "Creating channels is an admin action." }, 403);
      }
      return json(route, { id: `ch-${state.channelCreationRequests.length}` }, 201);
    }
    if (opts.guideChannels && path === "/v1/guide" && method === "GET") {
      const url = new URL(route.request().url());
      const fromMs = Number(url.searchParams.get("from") ?? Date.now());
      const toMs = Number(url.searchParams.get("to") ?? fromMs + 2 * 3_600_000);
      const halfHour = 1_800_000;
      const first = Math.floor(fromMs / halfHour) * halfHour;
      return json(route, {
        fromMs,
        toMs,
        channels: Array.from({ length: opts.guideChannels }, (_, i) => ({
          channelId: `ch-${i + 1}`,
          name: `Guide channel ${i + 1}`,
          number: i + 1,
          pendingCount: 0,
          status: "live",
          airings: Array.from({ length: Math.ceil((toMs - first) / halfHour) }, (_, j) => ({
            kind: "program",
            scheduleBlockId: `ch-${i + 1}-${j}`,
            startMs: first + j * halfHour,
            stopMs: first + (j + 1) * halfHour,
            series: `A series ${i + 1}`,
            title: `Episode ${j + 1}`,
          })),
        })),
      });
    }
    // The phone Guide and Watch read the viewer's lists; both are required, so the catch-all `{}`
    // would crash the page. Empty unless a guide is served.
    if (path === "/v1/me/channels" && method === "GET") {
      if (!opts.guideChannels) return json(route, { favourites: [], recent: [] });
      return json(route, {
        favourites: ["ch-1", "ch-2"].map((channelId) => ({ channelId, addedAt: new Date().toISOString() })),
        recent: [{ channelId: "ch-3", tunedAt: new Date().toISOString() }],
      });
    }
    // The channel page's header reads the shared now/next list; `channels` is required, so the
    // catch-all `{}` would crash it.
    if (path === "/v1/channels/now-next" && method === "GET") {
      return json(route, { channels: [] });
    }
    // It names what is on now from the channel's timeline too (#2859): `airings` is required, so
    // the catch-all `{}` crashed every channel page, with or without `channelDetail`.
    if (/^\/v1\/channels\/[^/]+\/timeline$/.test(path) && method === "GET") {
      const body: TimelineOutputBody = { airings: [], serverNowMs: Date.now() };
      return json(route, body);
    }
    if (path === "/v1/discovery/feedback" && method === "GET") {
      return json(route, []);
    }
    if (path.endsWith("/approve") && method === "POST") {
      const id = path.split("/").at(-2) ?? "";
      state.approvalRequests.push(id);
      state.approvalEdits.push(body());
      if (state.role !== "admin") {
        return json(route, { title: "Forbidden", detail: "Approving is an admin action." }, 403);
      }
      const found = state.proposals.find((p) => p.id === id);
      if (found) found.status = "approved";
      // Only the not-in-library item becomes an acquisition — the in-library one is
      // already playable and never enters the provisioning loop (§8).
      state.enqueued.push("series:tmdb:90012345");
      return json(route, { channelId: "ch-new", enqueued: 1 });
    }
    if (path === "/v1/titles") {
      return json(route, {
        titles: state.enqueued.map((key) => ({ key, mediaType: "series", state: "wanted" })),
      });
    }

    // The provider registry is fixed server data, answered whether or not the filler shell is
    // configured: a spec that mocks the filler pages itself still reads the real registry.
    if (path === "/v1/filler/providers" && method === "GET") {
      return json(route, { providers: fillerProviders });
    }

    // --- configured Filler shell -------------------------------------------------
    // Page-level browser contracts need complete empty DTOs, not a loose `{}`: the real
    // client deliberately trusts generated response shapes once the capability is enabled.
    if (opts.fillerEnabled) {
      if (path === "/v1/filler/watch") {
        return json(route, {
          health: "attention",
          sourcesOn: 2,
          sourcesReady: 2,
          sourcesTotal: 2,
          clips: 0,
          preparing: 0,
          needsYou: 0,
        });
      }
      // Manage › Quality reads the defect floor's report (#2034); the `{}` fallback would throw on `verdicts`.
      if (path === "/v1/filler/defects") {
        return json(route, {
          floorVersion: "floor-v3-provisional",
          clips: 0,
          unmeasured: 0,
          labelled: 0,
          verdicts: { pass: 0, fail: 0, undecided: 0, pending: 0 },
          scores: [],
          total: 0,
          rows: [],
        });
      }
      // The provider tells an address from words: an address comes back as the one source it names,
      // already checked.
      if (path === "/v1/filler/providers/archive/suggestions" && method === "GET") {
        if (/archive\.org\/details\//.test(url.searchParams.get("q") ?? "")) {
          return json(route, { exact: true, suggestions: [ARCHIVE_RESOLVED] });
        }
        return json(route, {
          exact: false,
          suggestions: [
            {
              provider: "archive",
              targetType: "collection",
              canonicalId: "classic_tv_commercials",
              canonicalUrl: "https://archive.org/details/classic_tv_commercials",
              title: "Classic TV Commercials",
              description: "Public commercials and station breaks",
              itemCount: 8457,
              alreadyAdded: false,
            },
          ],
        });
      }
      if (path === "/v1/filler/providers/archive/resolve" && method === "POST") {
        return json(route, ARCHIVE_RESOLVED);
      }
      if (path === "/v1/filler/providers/youtube/suggestions" && method === "GET") {
        if (/youtube\.com\//.test(url.searchParams.get("q") ?? "")) {
          return json(route, { exact: true, suggestions: [YOUTUBE_RESOLVED] });
        }
        return json(route, {
          exact: false,
          suggestions: [
            {
              provider: "youtube",
              targetType: "channel",
              canonicalId: "UC-retro-reels",
              canonicalUrl: "https://www.youtube.com/channel/UC-retro-reels/videos",
              title: "Retro Reels",
              description: "Found from “An hour of vintage station breaks”",
              alreadyAdded: false,
            },
            {
              provider: "youtube",
              targetType: "channel",
              canonicalId: "UC-broadcast-vault",
              canonicalUrl: "https://www.youtube.com/channel/UC-broadcast-vault/videos",
              title: "Broadcast Vault",
              description: "Found from “Classic local commercials”",
              alreadyAdded: false,
            },
          ],
        });
      }
      if (path === "/v1/filler/providers/youtube/resolve" && method === "POST") {
        return json(route, YOUTUBE_RESOLVED);
      }
      if (path === "/v1/filler/sources/fetch" && method === "POST") {
        const sourceId = url.searchParams.get("id") ?? "";
        state.fillerFetches.push(sourceId);
        return json(route, {
          sourceId,
          sourcesPolled: 1,
          queued: 2,
          skipped: 0,
          maxPerCheck: 10,
          total: 0,
          added: 0,
          updated: 0,
          pruned: 0,
        });
      }
      if (path === "/v1/filler/discover" && method === "GET") {
        const items = Array.from({ length: 20 }, (_, index) => ({
          id: `clip-${index + 1}`,
          title: `Found clip ${index + 1}`,
          url: `https://archive.org/details/clip-${index + 1}`,
          embedUrl: `https://archive.org/embed/clip-${index + 1}?autoplay=1`,
          date: "1978-01-01",
        }));
        return json(route, { items, total: items.length, licenceNote: "Check each item's licence." });
      }
      if (path === "/v1/filler/discover/stats" && method === "GET") {
        return json(route, { stats: {} });
      }
      const sourceItemMatch = path.match(/^\/v1\/filler\/sources\/([^/]+)\/items$/);
      if (sourceItemMatch && method === "POST") {
        const request = body() as { remoteId?: unknown; url?: unknown };
        state.fillerSourceItems.push({
          sourceId: decodeURIComponent(sourceItemMatch[1] ?? ""),
          remoteId: String(request.remoteId ?? ""),
          url: String(request.url ?? ""),
        });
        return json(route, { jobId: "e2e-source-item-acquisition" });
      }
      if (path === "/v1/filler/acquisitions/e2e-source-item-acquisition" && method === "GET") {
        const terminal =
          state.fillerAcquisitionStatus === "success" || state.fillerAcquisitionStatus === "error";
        return json(route, {
          id: "e2e-source-item-acquisition",
          trigger: "source",
          sourceId: "archive:long",
          status: state.fillerAcquisitionStatus,
          requested: 1,
          fetched: state.fillerAcquisitionStatus === "success" ? 1 : 0,
          skipped: 0,
          failed: state.fillerAcquisitionStatus === "error" ? 1 : 0,
          empty: 0,
          error: state.fillerAcquisitionStatus === "error" ? "Archive.org timed out" : undefined,
          startedAt: "2026-09-13T14:00:00Z",
          completedAt: terminal ? "2026-09-13T14:01:00Z" : undefined,
          updatedAt: terminal ? "2026-09-13T14:01:00Z" : "2026-09-13T14:00:00Z",
          outcome: {
            enrolled: state.fillerAcquisitionStatus === "success" ? 1 : 0,
            preparing: state.fillerAcquisitionStatus === "success" ? 1 : 0,
            needsDecision: 0,
            admitted: 0,
            rejected: 0,
            dismissed: 0,
          },
          artifacts: {
            staged: 0,
            published: 0,
            consumed: state.fillerAcquisitionStatus === "success" ? 1 : 0,
            repair: 0,
          },
        });
      }
      if (path === "/v1/filler/ingest" && method === "POST") {
        return json(route, { jobId: "e2e-filler-ingest" });
      }
      if (path === "/v1/filler/sources" && method === "POST") {
        return json(route, {
          id: "archive:classic_tv_commercials",
          uri: "classic_tv_commercials",
          label: "Classic TV Commercials",
          enabled: true,
        });
      }
      const sourcePatchMatch = path.match(/^\/v1\/filler\/sources\/(.+)$/);
      if (sourcePatchMatch && method === "PATCH") {
        const patch = body();
        state.fillerSourcePatches.push({
          id: decodeURIComponent(sourcePatchMatch[1] ?? ""),
          body: patch,
        });
        if (patch.automaticDownloads) {
          state.fillerSourcePolicy = patch.automaticDownloads as typeof state.fillerSourcePolicy;
        }
        return json(route, {});
      }
      if (path === "/v1/filler/sources") {
        const inheritedEvery = state.edits["filler.fetch.every"] ?? "6h";
        const inheritedEverySeconds = inheritedEvery === "0" ? 0 : Number.parseInt(inheritedEvery, 10) * 3600;
        const inheritedMax = Number(state.edits["filler.fetch.max_per_run"] ?? "10");
        const policy =
          state.fillerSourcePolicy.mode === "defaults"
            ? {
                mode: "defaults" as const,
                everySeconds: inheritedEverySeconds,
                maxPerCheck: inheritedMax,
              }
            : state.fillerSourcePolicy;
        const policySummary =
          policy.mode === "never"
            ? "Doesn’t download automatically. You can still look for clips yourself."
            : `${policy.mode === "defaults" ? "Uses your defaults: e" : "E"}very ${policy.everySeconds / 3600} hours, up to ${policy.maxPerCheck} clips each check.`;
        return json(route, {
          sources: [
            {
              id: "folder",
              uri: "/data/filler/a-deliberately-long-folder-name",
              kind: "folder",
              target: "/data/filler/a-deliberately-long-folder-name",
              detail: "watched directly — new files appear on the next pass",
              count: 0,
              configured: true,
              fetchable: true,
              enabled: true,
              effectiveEnabled: true,
              providerEnabled: true,
              switchable: true,
              removable: false,
              searchable: false,
              readiness: "ready",
              ready: true,
              locationSource: "installation",
              actions: ["fetch", "disable"],
            },
            {
              id: "provider:archive",
              kind: "archive",
              target: "Archive.org",
              detail: "collections you added",
              count: 0,
              configured: true,
              fetchable: false,
              enabled: true,
              effectiveEnabled: true,
              providerEnabled: true,
              switchable: false,
              removable: false,
              searchable: false,
              group: true,
              readiness: "ready",
              ready: true,
              locationSource: "missing",
              actions: ["configure", "disable"],
            },
            {
              id: "archive:long",
              uri: "classic_tv_commercials",
              pageUrl: "https://archive.org/details/classic_tv_commercials",
              kind: "archive",
              target: "Classic television commercials from a deliberately long collection name",
              detail: "an archive.org collection",
              count: 0,
              configured: true,
              fetchable: true,
              enabled: true,
              effectiveEnabled: true,
              providerEnabled: true,
              switchable: true,
              removable: true,
              searchable: true,
              parentId: "provider:archive",
              readiness: "ready",
              ready: true,
              locationSource: "installation",
              automaticDownloads: {
                ...policy,
                summary: policySummary,
                ...(policy.mode === "never" ? {} : { nextCheckAt: "2026-09-13T18:00:00Z" }),
              },
              actions: ["fetch", "search", "disable", "remove", "edit_location"],
            },
          ],
          total: 0,
        });
      }
      if (path === "/v1/filler/pool") {
        return json(route, { clips: 0, commercials: 0, eligible: 0, untagged: 0, channels: [] });
      }
      if (path === "/v1/filler/incoming") {
        return json(route, {
          preparing: { rows: [], total: 0 },
          needsHelp: { rows: [], total: 0 },
          recentlyReady: { rows: [], total: 0 },
        });
      }
      if (path === "/v1/filler/readiness") {
        return json(route, {
          ready: false,
          nextAction: "add_filler",
          repairs: { count: 0 },
          fetch: { enabled: false, catalogClips: 0 },
          storage: {
            automatic: true,
            state: "healthy",
            totalBytes: 64 * 1024 ** 3,
            freeBytes: 32 * 1024 ** 3,
            managedBytes: 0,
            reservedBytes: 0,
            filesystemReservedBytes: 0,
            softBudgetBytes: 6.4 * 1024 ** 3,
            hardReserveBytes: 6.4 * 1024 ** 3,
            availableBytes: 6.4 * 1024 ** 3,
          },
          pipeline: {
            runnable: 0,
            scheduled: 0,
            inProgress: 0,
            needsDecision: 0,
            awaitingSplit: 0,
            recoverable: 0,
            admitted: 0,
            rejected: 0,
            dismissed: 0,
          },
          pool: { clips: 0, commercials: 0, eligible: 0, untagged: 0, channels: [] },
          acquisitions: [],
          unused: [],
        });
      }
      if (path === "/v1/filler") return json(route, { clips: [], total: 0 });
    }

    // --- settings (the wizard's terminal act writes setup.completed here) ---------
    if (path === "/v1/settings" && method === "PATCH") {
      const edits = (body().edits as Record<string, string>) ?? {};
      Object.assign(state.edits, edits);
      if (edits["filler.research.monthly_limit"]) {
        state.fillerResearchStatus.requestLimit = Number(edits["filler.research.monthly_limit"]);
      }
      if (edits["filler.research.web_provider"]) {
        const provider = edits["filler.research.web_provider"] as "none" | "brave" | "searxng";
        state.fillerResearchStatus.provider = provider;
        state.fillerResearchStatus.configured = provider !== "none";
        state.fillerResearchStatus.state = provider === "none" ? "unconfigured" : "ready";
      }
      const results = Object.keys(state.edits).map((key) => ({ key, status: "saved" }));
      return json(route, { results });
    }
    if (path === "/v1/filler/research/status" && method === "GET") {
      return json(route, {
        structuredEnabled: state.edits["filler.research.enabled"] !== "false",
        month: "2026-09",
        ...state.fillerResearchStatus,
      });
    }
    if (path === "/v1/filler/research/test" && method === "POST") {
      const request = body();
      state.fillerResearchTests.push(request);
      state.fillerResearchStatus.requestCount += 1;
      state.fillerResearchStatus.lastSuccessAt = "2026-09-20T12:00:00Z";
      return json(route, {
        ok: true,
        message: "Web search is ready.",
        status: {
          structuredEnabled: true,
          month: "2026-09",
          ...state.fillerResearchStatus,
          provider: request.provider,
          configured: true,
          state: "ready",
        },
      });
    }
    if (path === "/v1/locations" && method === "GET") {
      const query = (url.searchParams.get("q") ?? "").toLowerCase();
      const locations = MOCK_LOCATIONS.filter((location) => location.label.toLowerCase().includes(query));
      return json(route, { locations });
    }
    if (path === "/v1/locations/resolve" && method === "POST") {
      return json(route, {
        location: {
          id: "5128581",
          label: "New York City, United States",
          country: "US",
          place: "5128581",
          source: "device",
        },
      });
    }
    if (path === "/v1/locations/suggestion" && method === "GET") {
      return json(route, {
        suggestion: {
          id: "country-US",
          label: "United States",
          country: "US",
          source: "proxy",
          approximate: true,
        },
      });
    }
    const savedLocation = path.match(/^\/v1\/locations\/([^/]+)$/);
    if (savedLocation && method === "GET") {
      const location = MOCK_LOCATIONS.find((candidate) => candidate.id === savedLocation[1]);
      return location
        ? json(route, { location })
        : json(route, { title: "Not Found", status: 404, detail: "Unknown place." }, 404);
    }
    if (path === "/v1/settings") {
      // A field per connection group so the Connections step (config-design §6) renders its
      // inline forms — otherwise the blocks are empty and the flow snapshot lies about the
      // real UI. One essential key each is enough; the reveal/sub-nav needs the groups.
      const connEntry = (key: string, group: string, doc: string) => ({
        key,
        group,
        kind: "string",
        doc,
        advanced: false,
        secret: false,
        set: false,
        provenance: "db" as const,
        value: state.edits[key] ?? "",
      });
      return json(route, {
        features: opts.fillerEnabled ? { filler: true } : {},
        settings: [
          connEntry("media_server.url", "connections.media_server", "Media server base URL."),
          connEntry("media_server.token", "connections.media_server", "Media server API token."),
          connEntry("tunarr.url", "connections.tunarr", "Tunarr base URL."),
          connEntry("seerr.url", "connections.requester", "Seerr base URL."),
          connEntry("tmdb.api_key", "connections.tmdb", "TMDB API key."),
          {
            // Internal playout cannot publish a tuner until the media server has a
            // machine-reachable Loomarr address. Keep this empty on the first visit so
            // the e2e snapshot proves the default path shows the required field and does
            // not silently treat the backend default as a complete answer.
            key: "server.public_url",
            label: "Loomarr address",
            group: "playout",
            kind: "url",
            doc: "Loomarr's address as the media server can reach it.",
            advanced: false,
            secret: false,
            set: Boolean(state.edits["server.public_url"]),
            provenance: "db",
            value: state.edits["server.public_url"] ?? "",
          },
          {
            // Who plays the channels (§9.1). Reads back whatever the wizard last PATCHed, so
            // picking Tunarr in the walk genuinely reshapes the remaining steps rather than
            // being a click the mock ignores.
            key: "playout.backend",
            group: "playout",
            kind: "enum",
            enum: ["internal", "tunarr"],
            doc: "Who streams a channel.",
            advanced: false,
            secret: false,
            set: true,
            provenance: "db",
            value: state.edits["playout.backend"] ?? "internal",
          },
          {
            key: "setup.completed",
            group: "advanced",
            kind: "bool",
            doc: "First-run wizard completed.",
            advanced: true,
            secret: false,
            set: true,
            provenance: "db",
            value: state.edits["setup.completed"] ?? "false",
          },
          {
            key: "filler.home_country",
            label: "Country",
            group: "filler",
            kind: "string",
            doc: "Country where the channels are watched.",
            advanced: false,
            secret: false,
            set: Boolean(state.edits["filler.home_country"]),
            provenance: "db",
            value: state.edits["filler.home_country"] ?? "",
          },
          {
            key: "filler.home_place",
            label: "Local area",
            group: "filler",
            kind: "string",
            doc: "City whose nearby TV stations count as local.",
            advanced: false,
            secret: false,
            set: Boolean(state.edits["filler.home_place"]),
            provenance: "db",
            value: state.edits["filler.home_place"] ?? "",
          },
          {
            key: "filler.local_radius_km",
            label: "Local station radius",
            group: "filler",
            kind: "int",
            doc: "How far from your city a TV station can be and still count as local, in kilometres.",
            advanced: false,
            secret: false,
            set: Boolean(state.edits["filler.local_radius_km"]),
            provenance: "db",
            value: state.edits["filler.local_radius_km"] ?? "100",
          },
          ...(opts.fillerEnabled
            ? [
                {
                  key: "filler.dir",
                  label: "Clip library",
                  group: "filler",
                  kind: "path",
                  doc: "Filler library directory.",
                  advanced: false,
                  secret: false,
                  set: true,
                  provenance: "db" as const,
                  value: state.edits["filler.dir"] ?? "/data/filler",
                },
                {
                  key: "filler.fetch.every",
                  label: "Look for new clips",
                  group: "filler",
                  kind: "duration",
                  presentation: "filler_download_schedule",
                  presets: [
                    { value: "0s", label: "Never" },
                    { value: "6h0m0s", label: "Every 6 hours" },
                    { value: "12h0m0s", label: "Every 12 hours" },
                    { value: "24h0m0s", label: "Daily" },
                    { value: "168h0m0s", label: "Weekly" },
                  ],
                  doc: "How often Loomarr checks enabled sources for new clips.",
                  advanced: false,
                  secret: false,
                  set: true,
                  provenance: "db" as const,
                  value: state.edits["filler.fetch.every"] ?? "6h0m0s",
                },
                {
                  key: "filler.fetch.max_per_run",
                  label: "Add up to",
                  group: "filler",
                  kind: "int",
                  doc: "The most clips each enabled source may add in one automatic check.",
                  advanced: false,
                  secret: false,
                  set: true,
                  provenance: "db" as const,
                  value: state.edits["filler.fetch.max_per_run"] ?? "10",
                },
                {
                  key: "filler.fetch.max_catalog_clips",
                  label: "Automatic-download catalog limit",
                  group: "filler",
                  kind: "int",
                  doc: "Stop downloading automatically once the catalog reaches this size.",
                  advanced: true,
                  secret: false,
                  set: true,
                  provenance: "db" as const,
                  value: "2000",
                },
                {
                  key: "filler.storage.library_budget_gb",
                  label: "Filler storage allowance",
                  group: "filler",
                  kind: "int",
                  doc: "How much space Loomarr may use for filler. Leave at 0 for automatic.",
                  advanced: false,
                  secret: false,
                  set: true,
                  provenance: "db" as const,
                  value: "0",
                },
                {
                  key: "filler.research.enabled",
                  label: "Find missing details automatically",
                  group: "filler",
                  owner: "filler.details",
                  kind: "bool",
                  presentation: "switch",
                  doc: "Look for a clip's likely time period and location using public sources.",
                  advanced: false,
                  secret: false,
                  set: true,
                  provenance: "db" as const,
                  value: state.edits["filler.research.enabled"] ?? "true",
                },
                ...(
                  [
                    ["filler.research.wikidata_enabled", "Wikidata"],
                    ["filler.research.wikipedia_enabled", "Wikipedia"],
                    ["filler.research.archive_enabled", "Archive.org"],
                    ["filler.research.loc_enabled", "Library of Congress"],
                  ] as const
                ).map(([key, label]) => ({
                  key,
                  label,
                  group: "filler",
                  owner: "filler.details",
                  kind: "bool",
                  presentation: "switch",
                  doc: `Search ${label}.`,
                  advanced: true,
                  secret: false,
                  set: true,
                  provenance: "db" as const,
                  value: state.edits[key] ?? "true",
                })),
                {
                  key: "filler.research.monthly_limit",
                  label: "Monthly web searches",
                  group: "filler",
                  owner: "filler.details",
                  kind: "int",
                  doc: "The most general-web searches Loomarr may make each month.",
                  advanced: true,
                  secret: false,
                  set: true,
                  provenance: "db" as const,
                  value: state.edits["filler.research.monthly_limit"] ?? "100",
                },
                {
                  key: "filler.research.searxng_url",
                  label: "SearXNG address",
                  group: "filler",
                  owner: "filler.details",
                  kind: "url",
                  doc: "The address of a self-hosted SearXNG server.",
                  advanced: true,
                  secret: false,
                  set: Boolean(state.edits["filler.research.searxng_url"]),
                  provenance: "db" as const,
                  value: state.edits["filler.research.searxng_url"] ?? "",
                },
              ]
            : []),
        ],
      });
    }

    // Anything the wizard doesn't need answers empty rather than 404-ing, so an
    // unrelated background query can't fail a flow assertion.
    return json(route, {});
  });

  // The suggestion journey's event stream, registered after the catch-all so it answers first. A
  // connection is held open and silent, as the server's is, until there is a frame to send; it then
  // answers with the frame and ends, and the app reconnects as it does after any drop. Only the
  // newest connection collects frames: after a reload or `goto`, a frame handed to the previous
  // page's connection would never reach the app. A newer connection wakes the older ones so they
  // stop waiting, and they are left unanswered, as the dead requests they belong to are.
  if (opts.proposalJourney || opts.eventStream) {
    await page.route("**/v1/events**", async (route) => {
      const stream = ++newestStream;
      for (const wake of frameWaiters.splice(0)) wake();
      while (stream === newestStream && pendingFrames.length === 0) {
        await new Promise<void>((wake) => frameWaiters.push(wake));
      }
      if (stream !== newestStream) return;
      await route.fulfill({
        status: 200,
        contentType: "text/event-stream",
        headers: { "cache-control": "no-cache" },
        body: `retry: 100\n\n${pendingFrames.splice(0).join("")}`,
      });
    });
  }

  return { state, sendFrame };
};

export type { MockBackend, MockOptions };
export { installMockBackend };
