import type { FillerSourcesOutputBody } from "@loomarr/api";
import {
  getFillerReadinessMockHandler,
  getListFillerProvidersMockHandler,
  getListFillerSourcesMockHandler,
  getMeMockHandler,
} from "@loomarr/api/msw";
import { renderUi } from "@loomarr/test-support";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { screen, waitFor } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fillerProviders } from "@/test/fixtures/filler";
import { server } from "@/test/msw/server";
import { SourcesTab } from "./sources-tab";

// SourcesTab is a thin wrapper: it owns the one query the Sources tab needs so the shell no
// longer runs it for a tab that may not be showing. `SourcesPanel` has its own tests for the
// switches, the add form and the per-source search — these cover only the seam.

const ADMIN = {
  local: true,
  offlineLogin: false,
  id: "u1",
  name: "Admin",
  role: "admin",
  autoApprove: true,
  disabled: false,
  quota: 0,
} as const;

const healthyReadiness = () =>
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
      scheduled: 0,
      inProgress: 0,
      needsDecision: 0,
      awaitingSplit: 0,
      recoverable: 0,
      ready: 0,
      complete: 0,
      rejected: 0,
      dismissed: 0,
    },
    pool: { clips: 0, breakBody: 0, eligible: 0, untagged: 0, channels: [] },
    acquisitions: [],
  });

// ⚠ `listed` replaces a `calls: string[]` array that recorded every url and was then searched for
// a substring. Reaching the resolver is a stronger claim than a string match: the handler is bound
// to the generated route, so it cannot fire for the wrong endpoint, and a request to a route with
// NO handler now fails the test outright instead of falling through to a catch-all `{}`.
const stubSources = (body: FillerSourcesOutputBody = { sources: [], total: 0 }) => {
  let listed = false;
  server.use(
    getMeMockHandler({ ...ADMIN }),
    healthyReadiness(),
    getListFillerSourcesMockHandler(() => {
      listed = true;
      return body;
    }),
  );
  return () => listed;
};

// ⚠ Hand-written: the failure is a STATUS, and this spec declares errors via `default:` (RFC 7807)
// rather than enumerating 5xx, so orval has no code to generate a handler from. A rename still
// fails loudly — the stale path stops matching and the component's real request goes unhandled.
const sourcesFail = () =>
  http.get("*/v1/filler/sources", () =>
    HttpResponse.json({ title: "Boom", detail: "the store is unreachable" }, { status: 500 }),
  );

const makeWrapper = () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
};

beforeEach(() => {
  server.use(getListFillerProvidersMockHandler({ providers: fillerProviders }));
});

describe("SourcesTab", () => {
  it("fetches the source list itself rather than being handed it", async () => {
    const wasListed = stubSources();
    renderUi(<SourcesTab onSelectSource={() => {}} onCloseSource={() => {}} />, { wrapper: makeWrapper() });

    await waitFor(() => expect(wasListed()).toBe(true));
  });

  it("renders a source the server returned", async () => {
    stubSources({
      sources: [
        {
          id: "folder",
          kind: "folder",
          target: "/data/filler",
          detail: "watched directly",
          count: 12,
          incoming: 0,
          configured: true,
          fetchable: false,
          enabled: true,
          effectiveEnabled: true,
          providerEnabled: true,
          switchable: true,
          removable: false,
          searchable: false,
          readiness: "ready",
          ready: true,
          locationSource: "installation",
          effectiveCountry: "US",
          actions: [],
        },
      ],
      total: 12,
    });
    renderUi(<SourcesTab onSelectSource={() => {}} onCloseSource={() => {}} />, { wrapper: makeWrapper() });

    expect(await screen.findByText("/data/filler")).toBeInTheDocument();
  });

  it("returns a stale source bookmark to the source index", async () => {
    stubSources();
    const closeSource = vi.fn();
    renderUi(
      <SourcesTab selectedSourceID="archive:removed" onSelectSource={() => {}} onCloseSource={closeSource} />,
      { wrapper: makeWrapper() },
    );

    await waitFor(() => expect(closeSource).toHaveBeenCalledOnce());
  });

  // ⚠ A failed list must still render the tab, not blank it. Sources is where an operator goes
  // to find out WHY filler is broken, so its own error is the least useful moment to lose the
  // screen. The panel threads `sourcesError` into the source list's error slot (it renders
  // beside the rows), so what this seam guarantees is that a 500 does not throw and the
  // local-source affordance survives — the operator can still act.
  it("stays renderable when the source list fails", async () => {
    server.use(getMeMockHandler({ ...ADMIN }), healthyReadiness(), sourcesFail());
    renderUi(<SourcesTab onSelectSource={() => {}} onCloseSource={() => {}} />, { wrapper: makeWrapper() });

    expect(await screen.findByText(/add a folder or library/i)).toBeInTheDocument();
  });
});
