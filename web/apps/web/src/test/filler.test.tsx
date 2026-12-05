import type { ClipDTO, FillerWatchOutputBody, ListTaxonomyOutputBody, MeBody } from "@loomarr/api";
import {
  getBulkRemoveFillerMockHandler,
  getBulkTagFillerMockHandler,
  getCreateTaxonMockHandler,
  getFillerIncomingMockHandler,
  getFillerPoolMockHandler,
  getFillerWatchMockHandler,
  getGetFillerSplitMockHandler,
  getIngestFillerMockHandler,
  getListFillerMockHandler,
  getListTaxonomyMockHandler,
  getMeMockHandler,
  getPreviewTaxonomyEditMockHandler,
  getSettingsListMockHandler,
  getSplitFillerMockHandler,
  getSyncFillerMockHandler,
  getTagFillerClipMockHandler,
} from "@loomarr/api/msw";
import { LoomarrProvider } from "@loomarr/design-system";
import { createTestQueryClient } from "@loomarr/test-support";
import { QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRouter, RouterProvider } from "@tanstack/react-router";
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Toaster } from "sonner";
import { beforeAll, describe, expect, it } from "vitest";
import { routeTree } from "@/routeTree.gen";
import { FakeEventSource } from "@/test/fake-event-source";
import { me } from "@/test/fixtures/users";
import { appHandlers } from "@/test/msw/handlers";
import { server } from "@/test/msw/server";

const ADMIN = me();
const MEMBER: MeBody = me({ role: "member" });

// ⚠ `playCount` and `playsCounted` are REQUIRED on ClipDTO and this fixture omitted both. It was
// typed `Record<string, unknown>`, so nothing objected — and `playsCounted` is precisely the field
// whose absence is indistinguishable from `false`, which the DTO's own comment says must render as
// "not counted" rather than "0".
const clip = (over: Partial<ClipDTO> = {}): ClipDTO => ({
  hash: "c1-hash",
  tunarrProgramId: "c1",
  name: "Crunchlings",
  role: "commercial",
  durationMs: 30000,
  era: 1992,
  audience: "kids",
  category: "cereal",
  tags: ["cereal", "food"],
  assertedTags: ["cereal"],
  tagged: true,
  needsDetails: false,
  playCount: 0,
  playsCounted: true,
  ...over,
});

type Opts = {
  features?: Record<string, boolean>;
  clips?: ClipDTO[];
  me?: MeBody;
  // Overrides the header pill's payload. Needed because `clips` here seeds the CATALOG, while the
  // server-owned watch projection also reports held work that stays out of the ordinary UI.
  watch?: FillerWatchOutputBody;
  taxonomy?: ListTaxonomyOutputBody;
};

// ⚠ The stub this replaces was a ten-branch `includes` ladder whose CORRECTNESS DEPENDED ON ITS
// ORDER, and it said so out loud: "Stubbed BEFORE the catch-all `/v1/filler` branch below, which
// would otherwise answer these with a clip list". That comment is the bug report. Three of the
// branches were wrong in ways nothing could see:
//
//   • `u.includes("/v1/filler/") && method === "PATCH"` matched BOTH `PATCH /v1/filler/tags`
//     (tag one clip) and `PATCH /v1/filler/sources/:id` (enable/disable a source). Three separate
//     assertions in this file then searched for "a PATCH, to anything" and read its body.
//   • `u.endsWith("/split")` and `u.includes("/v1/filler/splits/")` are two different endpoints
//     distinguished only by a trailing slash and a plural.
//   • route-prefix matching can make a collection action and single-clip tag write share a branch.
//
// Every one is route-bound now, and the recorded values below come from the resolver that owns
// the route rather than from a scan of the test's own call log.
const stubFiller = ({
  features = { filler: true, suggestions: true },
  clips = [clip()],
  me: who = ADMIN,
  watch,
  taxonomy,
}: Opts = {}) => {
  const tagPatches: unknown[] = [];
  const bulkRemoves: unknown[] = [];
  const bulkTags: unknown[] = [];
  const listQueries: string[] = [];
  const taxonCreates: unknown[] = [];
  let splits = 0;

  server.use(
    getMeMockHandler(who),
    getSyncFillerMockHandler({ total: 3, added: 2, updated: 1, pruned: 0 }),
    getIngestFillerMockHandler({ jobId: "job-1" }),
    // Split (V34): detection starts as a job; the review route reads the proposal back.
    getSplitFillerMockHandler(() => {
      splits += 1;
      return { jobId: "job-split-1" };
    }),
    getGetFillerSplitMockHandler({
      id: "sp-1",
      clipHash: "c1",
      createdAt: "2026-07-25T20:00:00Z",
      checkedLanguages: [],
      currentLanguages: [],
      segments: [{ index: 0, startMs: 0, endMs: 30000, name: "First ad" }],
    }),
    getTagFillerClipMockHandler(async ({ request }) => {
      tagPatches.push(await request.json());
      return clips[0] ?? clip();
    }),
    getCreateTaxonMockHandler(async ({ request }) => {
      const body = (await request.json()) as {
        slug: string;
        label: string;
        axis: "product" | "format" | "seasonal" | "audience-cue";
      };
      taxonCreates.push(body);
      return { ...body, assertedClips: 0, matchedClips: 0, storedClips: 0 };
    }),
    getPreviewTaxonomyEditMockHandler(async ({ request }) => {
      const body = (await request.json()) as { operation: "create" | "update" | "delete"; slug: string };
      const deleting = body.operation === "delete";
      return {
        directStoredClips: deleting ? 2 : 0,
        descendantStoredClips: 0,
        affectedStoredClips: deleting ? 2 : 0,
        affectedPlayableClips: deleting ? 1 : 0,
        descendants: [],
        savedChannelSelections: [],
        resolverTermsAdded: body.operation === "create" ? [body.slug] : [],
        resolverTermsRemoved: deleting ? [body.slug] : [],
        deleteBlocked: deleting,
      };
    }),
    getFillerPoolMockHandler({
      clips: clips.length,
      breakBody: clips.length,
      eligible: clips.length,
      untagged: 0,
      channels: [],
    }),
    getFillerIncomingMockHandler({
      preparing: { rows: [], total: 0 },
      needsHelp: { rows: [], total: 0 },
      recentlyReady: { rows: [], total: 0 },
    } as never),
    // The header pill's live status (§10 V38c). ⚠ Served here because the header reads it from
    // the SERVER — counts and health verdict both — rather than deriving them from the sources
    // list, which is admin-only and would leave a member's pill permanently grey.
    getFillerWatchMockHandler(
      watch ?? {
        health: "healthy",
        sourcesOn: 1,
        sourcesReady: 1,
        sourcesTotal: 2,
        clips: clips.length,
        preparing: 0,
        needsYou: 0,
      },
    ),
    getBulkRemoveFillerMockHandler(async ({ request }) => {
      bulkRemoves.push(await request.json());
      return { updated: 1, missing: 0 };
    }),
    getBulkTagFillerMockHandler(async ({ request }) => {
      bulkTags.push(await request.json());
      return { updated: 1, missing: 0 };
    }),
    getListFillerMockHandler(({ request }) => {
      // Honor the query string so a filter test proves the SERVER did the filtering.
      const params = new URL(request.url).searchParams;
      listQueries.push(params.toString());
      let out = clips;
      const hashes = params.getAll("hashes");
      if (hashes.length > 0) out = out.filter((c) => hashes.includes(c.hash));
      const q = params.get("q");
      if (q) out = out.filter((c) => c.name.toLowerCase().includes(q.toLowerCase()));
      const role = params.get("role");
      if (role) out = out.filter((c) => c.role === role);
      // ⚠ `total` is the count IGNORING limit/offset (§10 V51d's pager). It is required, and no
      // hand-rolled stub in this suite ever sent it.
      return { clips: out, total: out.length };
    }),
    // ⚠ FOUND BY THE GUARD. The tag editor reads the taxonomy to build its tag picker, and the
    // old catch-all answered it with `{}` — so `taxa` was undefined every time the editor opened
    // and the picker rendered from nothing.
    getListTaxonomyMockHandler(
      taxonomy ?? {
        taxa: [],
        totalClips: clips.length,
        taggedClips: 0,
        unclassifiedClips: clips.length,
        axisCoverage: [],
      },
    ),
    getSettingsListMockHandler({ features, settings: [] }),
    ...appHandlers(),
  );

  return { tagPatches, bulkRemoves, bulkTags, listQueries, taxonCreates, splitCount: () => splits };
};

const renderAt = (path: string) => {
  const queryClient = createTestQueryClient();
  const router = createRouter({
    routeTree,
    context: { queryClient },
    history: createMemoryHistory({ initialEntries: [path] }),
  });
  // LoomarrProvider as main.tsx mounts it: the Library's select box and chip are @loomarr/ui.
  render(
    <LoomarrProvider theme="dark">
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
        <Toaster />
      </QueryClientProvider>
    </LoomarrProvider>,
  );
  return router;
};

// The first render of a route transforms and evaluates its lazy chunks. That is the slowest part
// of a cold page test and it stretches with CPU load, so it happens here rather than inside the
// first test's 5 s budget (#4587).
beforeAll(async () => {
  const router = createRouter({ routeTree, context: { queryClient: createTestQueryClient() } });
  await Promise.all(
    ["/filler/incoming", "/filler/library", "/filler/taxonomy"].flatMap((path) =>
      router
        .matchRoutes(path)
        .map((match) =>
          router.loadRouteChunk(router.routesById[match.routeId as keyof typeof router.routesById]),
        ),
    ),
  );
});

describe("Filler page", () => {
  it("exposes one current Filler destination and one document heading on Incoming", async () => {
    stubFiller();
    renderAt("/filler/incoming");

    const sectionNavigation = await screen.findByRole("navigation", { name: "Filler sections" });
    // Incoming opens from the Manage hub (#1659), so Manage is the current section.
    const manage = within(sectionNavigation).getByRole("link", { name: /^manage$/i });

    expect(screen.getByRole("heading", { level: 1, name: "Filler" })).toBeInTheDocument();
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    expect(within(sectionNavigation).getAllByRole("link", { current: "page" })).toHaveLength(1);
    expect(manage).toHaveAttribute("aria-current", "page");
  });
  it("lists the catalog with each clip's match tags", async () => {
    stubFiller();
    renderAt("/filler/library");
    expect(await screen.findByText("Crunchlings")).toBeInTheDocument();
    // §10 V45a era label: a SPECIFIC year renders plain (the tagger grounds a literal year, §8), only
    // a decade boundary gets the "s". 1992 → "1992", not the old nonsense "1992s".
    expect(screen.getByText("1992")).toBeInTheDocument();
  });

  // Search is executed SERVER-side (§7.2 name LIKE) rather than filtering in memory —
  // the store already indexes these columns and the catalog can run to thousands.
  it("sends the search term to the server", async () => {
    const { listQueries } = stubFiller({
      clips: [
        clip(),
        clip({ hash: "c2-hash", tunarrProgramId: "c2", name: "Shell Squad figures", category: "toys" }),
      ],
    });
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");

    await userEvent.type(screen.getByLabelText("Search"), "shell");

    await screen.findByText("Shell Squad figures");
    expect(screen.queryByText("Crunchlings")).not.toBeInTheDocument();
    // The query params are read off the REQUEST inside the handler bound to `GET /v1/filler`, so
    // this cannot be satisfied by a `q=shell` appearing on some other endpoint's URL.
    expect(
      listQueries.some((s) => new URLSearchParams(s).get("q") === "shell"),
      "the filter must reach the API, not filter a cached list",
    ).toBe(true);
  });

  // ⚠ There are no whole-catalog Sync or AI-tag buttons (V38c, maintainer), so no test here asks
  // for them.
  //
  // Neither was work an operator should have to remember to start: the sync runs on its own
  // schedule and drains the watch folder every pass, and tagging follows it. A button for
  // something that already happens invites the reading that it does NOT happen unless pressed.
  // This test is what stops them being re-added by reflex.
  it("offers no whole-catalog sync or tag button — that work runs on its own", async () => {
    stubFiller();
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");

    expect(screen.queryByRole("button", { name: /^sync$/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /ai tag/i })).not.toBeInTheDocument();
  });

  // The mock's `watchLine`: what is on, what is held, when anything last arrived. ⚠ "N of M
  // sources on" rather than a bare count — an operator who switched a source off wants to see
  // that, and "3 sources" on an install where one is dark is a reassuring lie.
  it("heads the page with how many sources are on", async () => {
    stubFiller();
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");

    expect(await screen.findByText(/\d+ of \d+ sources on/i)).toBeInTheDocument();
  });

  // ⚠ **A clip being prepared must not read as a missing clip.** Auto-fetch holds everything it
  // downloads while it is prepared, so the FIRST successful fetch leaves the catalog at zero and
  // Incoming full. The header said "5 of 5 sources on · 0 clips" on an install that had just
  // pulled twelve — a working fetcher rendered as a broken one.
  //
  // The counts stay SEPARATE clauses. Summing them would be the opposite lie: it would claim a
  // channel can play clips that are not ready yet. And "getting ready" is not "need you" (#2733):
  // only the choices Incoming lists need the operator.
  it("says how many clips are getting ready rather than reporting an empty catalog", async () => {
    stubFiller({
      clips: [],
      watch: {
        health: "healthy",
        sourcesOn: 5,
        sourcesReady: 5,
        sourcesTotal: 5,
        clips: 0,
        preparing: 12,
        needsYou: 2,
      },
    });
    renderAt("/filler/library");

    expect(await screen.findByText(/0 clips · 12 getting ready · 2 need you/i)).toBeInTheDocument();
  });

  // The mirror: with nothing waiting the clauses are absent entirely, not "0 need you". A
  // permanent zero is noise, and noise in a status line is how an operator learns to stop reading it.
  it("omits the waiting clauses when nothing is waiting", async () => {
    stubFiller({
      watch: {
        health: "healthy",
        sourcesOn: 5,
        sourcesReady: 5,
        sourcesTotal: 5,
        clips: 9,
        preparing: 0,
        needsYou: 0,
      },
    });
    renderAt("/filler/library");

    await screen.findByText(/9 clips/i);
    expect(screen.queryByText(/need you/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/getting ready/i)).not.toBeInTheDocument();
  });

  it("explains rather than listing when no filler folder is configured", async () => {
    stubFiller({ features: { filler: false } });
    renderAt("/filler/library");
    expect(await screen.findByText(/no filler folder configured/i)).toBeInTheDocument();
  });

  // ⚠ TWO ingest tests were here and are DELETED with the panel they drove (V38b, retired-ok):
  // one asserted the degraded-install copy, the other typed a URL and clicked Download.
  //
  // They are not replaced, because the behaviour is not relocated — it is gone. Clips arrive
  // because you added a SOURCE: registration, per-row search, an approved pull, or the auto-fetch
  // job, each of which has its own coverage. A test kept alive against a deleted surface is worse
  // than no test: it passes by rendering something nobody can reach.
  //
  // ⚠ The `loomarr:filler` (retired-ok) absence assertion went with them. That check now lives
  // where it belongs — `scripts/check-retired.sh` greps the whole tree for the dead image name,
  // which is stronger than one component test asserting one string is missing from one panel.

  it("opens the tag editor and saves corrected structural and grounded facts", async () => {
    const { tagPatches } = stubFiller({
      clips: [clip({ role: "commercial", name: "Some Trailer", brand: "Wrong brand" })],
    });
    renderAt("/filler/library");
    await screen.findByText("Some Trailer");

    await userEvent.click(screen.getByRole("button", { name: /view details for/i }));
    await userEvent.click(await screen.findByRole("button", { name: /^edit details$/i }));

    // Scoped to the editor's region: the page's own Kind/Audience FILTERS share those
    // visible names, which is why the editor is a labelled region in the first place.
    // Open the editor's Type select, then pick "Trailer": its choices are radios inside the
    // select's own group, so both are found within the region.
    const editor = await screen.findByRole("region", { name: /edit details: some trailer/i });
    await userEvent.click(within(editor).getByRole("button", { name: /^Type/ }));
    await userEvent.click(await within(editor).findByRole("radio", { name: "Trailer" }));
    await userEvent.clear(within(editor).getByLabelText("Advertiser"));
    await userEvent.type(within(editor).getByLabelText("Advertiser"), "Larkspur Bros.");
    await userEvent.click(within(editor).getByRole("button", { name: /save details/i }));

    // ⚠ Was `find(([, i]) => i?.method === "PATCH")` — "a PATCH, to anything". `tagPatches` is fed
    // only by the resolver bound to `PATCH /v1/filler/tags`.
    await expect.poll(() => tagPatches).toHaveLength(1);
    expect((tagPatches[0] as { role: string }).role).toBe("trailer");
    expect((tagPatches[0] as { brand: string }).brand).toBe("Larkspur Bros.");
  });

  it("round-trips only directly assigned tags, never inherited rollups", async () => {
    const { tagPatches } = stubFiller({
      clips: [clip({ tags: ["cereal", "food"], assertedTags: ["cereal"] })],
      taxonomy: {
        totalClips: 1,
        taggedClips: 1,
        unclassifiedClips: 0,
        axisCoverage: [],
        taxa: [
          { slug: "food", label: "Food", axis: "product", assertedClips: 0, matchedClips: 1, storedClips: 0 },
          {
            slug: "cereal",
            label: "Cereal",
            axis: "product",
            parent: "food",
            assertedClips: 1,
            matchedClips: 1,
            storedClips: 1,
          },
        ],
      },
    });
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");

    await userEvent.click(screen.getByRole("button", { name: /view details for/i }));
    await userEvent.click(await screen.findByRole("button", { name: /^edit details$/i }));
    const editor = await screen.findByRole("region", { name: /edit details: crunchlings/i });
    await userEvent.click(within(editor).getByText("Topics and tags"));
    expect(within(editor).getByRole("button", { name: /cereal$/i })).toHaveAttribute("aria-pressed", "true");
    expect(within(editor).getByRole("button", { name: "Food" })).toHaveAttribute("aria-pressed", "false");
    const derived = within(editor).getByRole("region", { name: "Derived matches" });
    expect(within(derived).getByText("Food")).toBeInTheDocument();
    expect(within(derived).getByText(/read only/i)).toBeInTheDocument();
    await userEvent.click(within(editor).getByRole("button", { name: /save details/i }));

    await expect.poll(() => tagPatches).toHaveLength(1);
    expect((tagPatches[0] as { tags: string[] }).tags).toEqual(["cereal"]);
  });

  it("makes taxonomy hierarchy and coverage understandable, then links into the matching catalog", async () => {
    const { listQueries } = stubFiller({
      taxonomy: {
        totalClips: 12,
        taggedClips: 10,
        unclassifiedClips: 2,
        axisCoverage: [
          { axis: "product", taggedClips: 7, untaggedClips: 5 },
          { axis: "format", taggedClips: 3, untaggedClips: 9 },
          { axis: "seasonal", taggedClips: 1, untaggedClips: 11 },
          { axis: "audience-cue", taggedClips: 2, untaggedClips: 10 },
        ],
        taxa: [
          { slug: "food", label: "Food", axis: "product", assertedClips: 1, matchedClips: 7, storedClips: 2 },
          {
            slug: "cereal",
            label: "Cereal",
            axis: "product",
            parent: "food",
            assertedClips: 4,
            matchedClips: 4,
            storedClips: 4,
          },
        ],
      },
    });
    const router = renderAt("/filler/taxonomy");

    expect(await screen.findByText("10 / 12")).toBeInTheDocument();
    expect(screen.getAllByText("Products & topics")).toHaveLength(2);
    await userEvent.click(screen.getByText("Manage vocabulary"));
    expect(screen.getByText("1 direct")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Food" }));
    await userEvent.click(screen.getByRole("button", { name: "Review removal" }));
    expect(
      await screen.findByText(/retag 2 directly assigned stored clips before removing/i),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Confirm removal" })).toBeDisabled();
    await userEvent.click(screen.getByRole("link", { name: "7 clips" }));

    await expect.poll(() => router.state.location.pathname).toBe("/filler/library");
    expect(router.state.location.search).toMatchObject({ taxon: "food" });
    await expect
      .poll(() => listQueries.some((query) => new URLSearchParams(query).get("taxon") === "food"))
      .toBe(true);

    await router.navigate({ to: "/filler/taxonomy" });
    await userEvent.click(await screen.findByRole("link", { name: /browse 5 without/i }));
    await expect.poll(() => router.state.location.search).toMatchObject({ withoutAxis: "product" });
    await expect
      .poll(() => listQueries.some((query) => new URLSearchParams(query).get("withoutAxis") === "product"))
      .toBe(true);
  });

  it("lets an admin add a grounded classifier term from the taxonomy surface", async () => {
    const { taxonCreates } = stubFiller({
      taxonomy: { totalClips: 0, taggedClips: 0, unclassifiedClips: 0, axisCoverage: [], taxa: [] },
    });
    renderAt("/filler/taxonomy");
    await screen.findByText("Manage vocabulary");
    await userEvent.click(screen.getByText("Manage vocabulary"));
    const addProduct = screen.getAllByRole("button", { name: "Add" })[0];
    if (!addProduct) throw new Error("product vocabulary Add button missing");
    await userEvent.click(addProduct);

    await userEvent.type(screen.getByLabelText("Label"), "Breakfast cereal");
    await userEvent.type(screen.getByLabelText("Slug"), "breakfast-cereal");
    await userEvent.click(screen.getByRole("button", { name: "Review changes" }));
    expect(await screen.findByText("No stored clip classifications will change.")).toBeInTheDocument();
    expect(screen.getByText(/starts resolving: breakfast-cereal/i)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Confirm add" }));

    await expect
      .poll(() => taxonCreates)
      .toEqual([
        {
          slug: "breakfast-cereal",
          label: "Breakfast cereal",
          axis: "product",
          synonyms: [],
          retiredAliases: [],
        },
      ]);
  });

  it("names the auto-fetch ceiling that paused unattended acquisition", async () => {
    stubFiller({
      watch: {
        health: "healthy",
        sourcesOn: 2,
        sourcesReady: 2,
        sourcesTotal: 2,
        clips: 2000,
        preparing: 0,
        needsYou: 0,
        autoFetch: {
          enabled: true,
          stoppedBy: "catalog",
          catalogClips: 2000,
          maxCatalog: 2000,
        },
      },
    });
    renderAt("/filler/library");

    expect(await screen.findByText("Automatic fetching is paused")).toBeInTheDocument();
    expect(screen.getByText(/2,000 of 2,000 catalog clips/i)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Review limits" })).toHaveAttribute(
      "href",
      "/filler/settings/storage",
    );
  });

  // §10 era grounding (V34): an era-less clip shows no year, and the admin's explicit correction
  // PATCHes it — carrying the clip's existing audience, because the BE's UpdateClipClassification
  // writes era and audience unconditionally and a bare {era} would wipe audience. `category` is
  // NOT sent (§10 V45a): it's a derived shadow of the taxonomy tags, and this edit never touches tags.
  it("corrects a year explicitly without losing other grounded details", async () => {
    const { tagPatches } = stubFiller({
      clips: [
        clip({
          era: 0,
          audience: "kids",
          tags: ["cereal", "food"],
          assertedTags: ["cereal"],
          category: "cereal",
          tagged: false,
        }),
      ],
    });
    renderAt("/filler/library");
    await userEvent.click(await screen.findByRole("button", { name: /view details for crunchlings/i }));
    expect(screen.queryByText("1985s?")).not.toBeInTheDocument();
    expect(tagPatches).toEqual([]);
    await userEvent.click(await screen.findByRole("button", { name: /^edit details$/i }));
    const editor = await screen.findByRole("region", { name: /edit details: crunchlings/i });
    await userEvent.type(within(editor).getByLabelText("Year"), "1985");
    await userEvent.click(within(editor).getByRole("button", { name: /save details/i }));
    await expect.poll(() => tagPatches).toHaveLength(1);
    expect(tagPatches[0]).toMatchObject({ hash: "c1-hash", era: 1985, audience: "kids", tags: ["cereal"] });
    expect(tagPatches[0]).not.toHaveProperty("category");
  });
  // ⚠ THE FOOTGUN, pinned at the page level. `UpdateClipClassification` overwrites era and audience on
  // every call, so a cycle that PATCHed only the clicked field would silently wipe the other —
  // once per click, not once per dialog. This asserts the whole tag row travels with a single
  // cycled chip. `category` is NOT part of the body (§10 V45a): it's a derived shadow, and a
  // cycle never touches the clip's taxonomy tags — omitting `tags` leaves them, and therefore
  // the shadow, unchanged server-side.
  it("saves an audience correction with the unchanged year and direct tag set", async () => {
    const { tagPatches } = stubFiller({
      clips: [
        clip({
          era: 1990,
          audience: "kids",
          category: "cereal",
          tags: ["cereal", "food"],
          assertedTags: ["cereal"],
          tagged: true,
        }),
      ],
    });
    renderAt("/filler/library");
    await userEvent.click(await screen.findByRole("button", { name: /view details for crunchlings/i }));
    await userEvent.click(await screen.findByRole("button", { name: /^edit details$/i }));
    const editor = await screen.findByRole("region", { name: /edit details: crunchlings/i });
    await userEvent.click(within(editor).getByRole("button", { name: /^Audience/ }));
    await userEvent.click(await within(editor).findByRole("radio", { name: "Family" }));
    expect(tagPatches).toEqual([]);
    await userEvent.click(within(editor).getByRole("button", { name: /save details/i }));
    await expect.poll(() => tagPatches).toHaveLength(1);
    expect(tagPatches[0]).toMatchObject({ hash: "c1-hash", era: 1990, audience: "family", tags: ["cereal"] });
  });
  // Members can inspect clips, but metadata corrections remain admin-only (§19).
  it("keeps clip inspection read-only for a member", async () => {
    // ⚠ `isComposite` is deliberate. Since V54 A8 the split action renders only on a compilation,
    // so a member test using the DEFAULT 30s commercial would assert the absence of a button that
    // is absent for everyone — passing whether or not the admin gate exists. The clip must be one
    // an ADMIN would see the button on, or this line tests nothing.
    stubFiller({
      me: MEMBER,
      clips: [clip({ era: 0, tagged: false, isComposite: true, durationMs: 900_000 })],
    });
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");
    expect(screen.queryByText("1985s?")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /split into clips/i })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /view details for crunchlings/i }));
    expect(screen.queryByRole("button", { name: /^edit details$/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /confirm 1985/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /split into clips/i })).not.toBeInTheDocument();
  });

  // ⚠ Splitting a 30-second commercial is a full-decode search for adverts inside one advert:
  // minutes of GPU, contending with playout, to find nothing. The action was offered on every
  // card in the catalog (§10 V54 A8).
  it("does not offer splitting on a clip that is not a compilation", async () => {
    stubFiller({ clips: [clip()] }); // the default: a 30s commercial
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");
    expect(screen.queryByRole("button", { name: /split into clips/i })).not.toBeInTheDocument();
  });

  // The confirmation itself: the first click must ask, not act.
  it("asks before starting a split, and starts nothing if the operator backs out", async () => {
    const { splitCount } = stubFiller({ clips: [clip({ isComposite: true, durationMs: 900_000 })] });
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");

    await userEvent.click(screen.getByRole("button", { name: /split into clips/i }));

    // The dialog is up and it names the cost — an operator deciding needs to know it is minutes
    // of decoding, and that nothing is destroyed either way.
    expect(await screen.findByRole("heading", { name: /split .*into clips\?/i })).toBeInTheDocument();
    expect(screen.getByText(/several minutes/i)).toBeInTheDocument();
    expect(screen.getByText(/nothing enters the catalog yet/i)).toBeInTheDocument();

    // ⚠ THE assertion. Opening the dialog must not have fired the job — the whole defect was that
    // the first click already had.
    expect(splitCount()).toBe(0);

    await userEvent.click(screen.getByRole("button", { name: /cancel/i }));
    expect(splitCount()).toBe(0);
  });

  // The V34 handoff: POST returns a job id, the terminal filler_split frame carries the
  // proposal id, and the app navigates to the review gate, which reads the proposal back.
  it("starts split detection and navigates to the review on the success frame", async () => {
    // ⚠ A COMPILATION now, because the action is offered only on one (§10 V54 A8) — and the split
    // is confirmed rather than fired on the first click.
    const { splitCount } = stubFiller({ clips: [clip({ isComposite: true, durationMs: 900_000 })] });
    const router = renderAt("/filler/library");
    await screen.findByText("Crunchlings");

    await userEvent.click(screen.getByRole("button", { name: /split into clips/i }));
    await userEvent.click(await screen.findByRole("button", { name: /find the clips/i }));
    // ⚠ `u.endsWith("/split")` was one trailing character away from `/v1/filler/splits/:id`, the
    // read that follows it. Two endpoints, one predicate.
    await expect.poll(splitCount, { message: "the action should POST the split job" }).toBe(1);
    // The status line now reads the clip's NAME (§10 V45a): `ClipDTO` carries no path any more,
    // and a content hash is meaningless to read in a sentence.
    expect(await screen.findByText(/detecting cuts in crunchlings/i)).toBeInTheDocument();

    act(() => {
      FakeEventSource.broadcast("filler_split", { jobId: "job-split-1", clipHash: "c1", status: "running" });
    });
    act(() => {
      FakeEventSource.broadcast("filler_split", {
        jobId: "job-split-1",
        clipHash: "c1",
        status: "success",
        proposalId: "sp-1",
        segments: 1,
      });
    });

    expect(await screen.findByRole("heading", { name: /review clips/i })).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/filler/splits/sp-1");
  });

  it("surfaces the split job's terminal error instead of navigating", async () => {
    stubFiller({ clips: [clip({ isComposite: true, durationMs: 900_000 })] });
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");
    await userEvent.click(screen.getByRole("button", { name: /split into clips/i }));
    await userEvent.click(await screen.findByRole("button", { name: /find the clips/i }));

    act(() => {
      FakeEventSource.broadcast("filler_split", {
        jobId: "job-split-1",
        clipHash: "c1",
        status: "error",
        error: "ffprobe found no streams",
        segments: 0,
      });
    });

    expect(await screen.findByText("ffprobe found no streams")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: /review split/i })).not.toBeInTheDocument();
  });

  // --- bulk selection (V35) ---

  it("shows the bulk bar only once something is selected", async () => {
    stubFiller();
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");

    expect(screen.queryByText(/clip selected/i)).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("checkbox", { name: /select crunchlings/i }));

    expect(await screen.findByText("1 clip selected")).toBeInTheDocument();
  });

  // ⚠ The copy is a promise. The server's action is a TOMBSTONE — the clip leaves the catalog
  // and stops being used in breaks, and the file stays where the operator put it. A label
  // saying "Delete" would describe something Loomarr deliberately does not do.
  it("offers removal in terms of the catalog, never the files", async () => {
    stubFiller();
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");
    await userEvent.click(screen.getByRole("checkbox", { name: /select crunchlings/i }));

    const remove = await screen.findByRole("button", { name: /remove from catalog/i });
    await userEvent.hover(remove);
    expect(await screen.findByText(/files stay/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^delete/i })).not.toBeInTheDocument();
  });

  it("bulk-removes the selection through the bulk route", async () => {
    const { bulkRemoves } = stubFiller();
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");
    await userEvent.click(screen.getByRole("checkbox", { name: /select crunchlings/i }));
    await userEvent.click(await screen.findByRole("button", { name: /remove from catalog/i }));

    // §10 V45a: the bulk endpoint takes HASHES (the wire identity `selected` is built from), matching
    // the single-clip PATCH. The backend resolves hash → path internally for the path-keyed tombstone.
    await expect.poll(() => bulkRemoves).toEqual([{ hashes: ["c1-hash"] }]);
  });

  // ⚠ Each dropdown sends ONLY its own field. A bar that posted all three would blank whatever
  // the operator had not touched — the failure the server's per-field optionality prevents, and
  // which only holds if the client sends a partial body.
  it("sends only the tag field the operator picked", async () => {
    const { bulkTags } = stubFiller();
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");
    await userEvent.click(screen.getByRole("checkbox", { name: /select crunchlings/i }));

    // ⚠ "Set audience", not "Audience": the catalog's filter bar already owns that name, and
    // the first draft of this test found two comboboxes. The distinct label is the fix, and
    // this assertion is what keeps them distinct.
    await userEvent.selectOptions(await screen.findByRole("combobox", { name: "Set audience" }), "family");

    // §10 V45a: bulk edit is hash-keyed (see the bulk-remove test above).
    await expect.poll(() => bulkTags).toEqual([{ hashes: ["c1-hash"], audience: "family" }]);
  });

  // A member cannot bulk-edit, so the control that would 403 is simply absent rather than
  // present-and-failing.
  it("gives a member no way to select clips", async () => {
    stubFiller({ me: MEMBER });
    renderAt("/filler/library");
    await screen.findByText("Crunchlings");

    expect(screen.queryByRole("checkbox", { name: /select crunchlings/i })).not.toBeInTheDocument();
  });
});
