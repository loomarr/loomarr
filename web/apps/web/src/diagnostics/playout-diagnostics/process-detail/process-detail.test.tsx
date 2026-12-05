import { getGetDiagnosticProcessMockHandler } from "@loomarr/api/msw";
import { createTestQueryClient, renderUi } from "@loomarr/test-support";
import { QueryClientProvider } from "@tanstack/react-query";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { describe, expect, it, vi } from "vitest";
import { server } from "@/test/msw/server";
import { ProcessDetail } from "./process-detail";

const run = {
  id: "process-1",
  purpose: "channel-segment",
  status: "succeeded" as const,
  startedAt: 1_780_000_000_000,
  updatedAt: 1_780_000_001_000,
  channelId: "channel-7",
  outputBytes: 0,
  discardedLines: 0,
};

describe("ProcessDetail", () => {
  it("says when no progress samples are retained and opens the Channel", async () => {
    server.use(
      getGetDiagnosticProcessMockHandler({ run, progress: [], progressTruncated: false }),
      http.get("/v1/diagnostics/processes/process-1/output", () => new HttpResponse("line")),
    );
    const onOpenChannel = vi.fn();
    renderUi(
      <QueryClientProvider client={createTestQueryClient()}>
        <ProcessDetail run={run} onOpenChannel={onOpenChannel} />
      </QueryClientProvider>,
    );
    expect(await screen.findByText("No progress samples retained for this run.")).toBeInTheDocument();
    expect(await screen.findByText("line")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Open Channel" }));
    expect(onOpenChannel).toHaveBeenCalledWith("channel-7");
  });
});
