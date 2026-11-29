import { HttpResponse, http } from "msw";
import { describe, expect, it } from "vitest";
import { server } from "@/test/msw/server";
import { OutputError, readOutput, visibleOutput } from "./read-output";

const text = "[2026-08-24T01:00:00Z] frame=120 healthy\n[2026-08-24T01:00:01Z] WARNING retry";

describe("visibleOutput", () => {
  it("keeps only the lines that match, ignoring case and surrounding space", () => {
    expect(visibleOutput(text, "  warning ", true)).toBe("[2026-08-24T01:00:01Z] WARNING retry");
    expect(visibleOutput(text, "", true)).toBe(text);
  });

  it("drops the leading timestamps on request", () => {
    expect(visibleOutput(text, "", false)).toBe("frame=120 healthy\nWARNING retry");
  });
});

describe("readOutput", () => {
  it("reads the text and the truncation headers", async () => {
    server.use(
      http.get(
        "/v1/diagnostics/processes/process-1/output",
        () =>
          new HttpResponse("line", {
            headers: { "X-Diagnostic-Truncated": "true", "X-Diagnostic-Discarded-Lines": "3" },
          }),
      ),
    );
    await expect(readOutput("process-1")).resolves.toEqual({ text: "line", discarded: 3, truncated: true });
  });

  it("throws the response status", async () => {
    server.use(
      http.get("/v1/diagnostics/processes/process-1/output", () => new HttpResponse(null, { status: 410 })),
    );
    await expect(readOutput("process-1")).rejects.toEqual(new OutputError(410));
  });
});
