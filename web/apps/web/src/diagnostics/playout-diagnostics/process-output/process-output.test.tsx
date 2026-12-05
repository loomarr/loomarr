import { createTestQueryClient, renderUi } from "@loomarr/test-support";
import { QueryClientProvider } from "@tanstack/react-query";
import { screen } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { describe, expect, it } from "vitest";
import { server } from "@/test/msw/server";
import { ProcessOutput } from "./process-output";

const run = {
  id: "process-1",
  purpose: "channel-segment",
  status: "succeeded" as const,
  startedAt: 1_780_000_000_000,
  updatedAt: 1_780_000_001_000,
  outputBytes: 0,
  discardedLines: 0,
};

const renderOutput = (status: number) => {
  server.use(
    http.get("/v1/diagnostics/processes/process-1/output", () => new HttpResponse(null, { status })),
  );
  renderUi(
    <QueryClientProvider client={createTestQueryClient()}>
      <ProcessOutput run={run} />
    </QueryClientProvider>,
  );
};

describe("ProcessOutput", () => {
  it("says retention expired for a 410", async () => {
    renderOutput(410);
    expect(await screen.findByText(/Output retention expired/)).toBeInTheDocument();
  });

  it("says output is unavailable for a 501", async () => {
    renderOutput(501);
    expect(await screen.findByText(/unavailable in this runtime/)).toBeInTheDocument();
  });
});
