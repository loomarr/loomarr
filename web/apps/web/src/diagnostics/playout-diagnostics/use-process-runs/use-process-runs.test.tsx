import { getListDiagnosticProcessesMockHandler } from "@loomarr/api/msw";
import { createTestQueryClient } from "@loomarr/test-support";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";
import { server } from "@/test/msw/server";
import type { DiagnosticsSearch } from "../../diagnostics-page";
import { processParams, useProcessRuns } from "./use-process-runs";

const filters: DiagnosticsSearch = {
  view: "process",
  range: "1h",
  order: "newest",
  level: "all",
  source: "all",
  subsystem: "",
  text: "",
  processRange: "1h",
  processStatus: "all",
  processPurpose: "",
  processChannelId: "",
  processJobId: "",
};

describe("processParams", () => {
  it("ends the window at now and leaves out blank filters", () => {
    expect(processParams(filters, undefined, 10_000_000)).toEqual({
      from: 6_400_000,
      to: 10_000_000,
      limit: 50,
    });
  });

  it("sends the cursor, status and trimmed text filters", () => {
    expect(
      processParams(
        {
          ...filters,
          processStatus: "failed",
          processPurpose: " segment ",
          processChannelId: "c",
          processJobId: "j",
        },
        "older",
        10_000_000,
      ),
    ).toMatchObject({ cursor: "older", status: "failed", purpose: "segment", channelId: "c", jobId: "j" });
  });
});

describe("useProcessRuns", () => {
  it("pages older and back to the newest", async () => {
    server.use(getListDiagnosticProcessesMockHandler({ items: [], nextCursor: "older" }));
    const client = createTestQueryClient();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(() => useProcessRuns(filters), { wrapper });
    await waitFor(() => expect(result.current.canGoOlder).toBe(true));
    act(() => {
      result.current.older();
    });
    expect(result.current.page).toBe(2);
    expect(result.current.canGoNewer).toBe(true);
    act(() => result.current.firstPage());
    expect(result.current.page).toBe(1);
  });
});
