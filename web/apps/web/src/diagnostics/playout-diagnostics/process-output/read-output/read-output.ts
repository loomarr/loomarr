import * as diagnosticsApi from "@loomarr/api/endpoints/diagnostics";
import type { OutputResult } from "../process-output.type";

class OutputError extends Error {
  constructor(readonly status: number) {
    super(`Process output request failed: ${status}`);
  }
}

const readOutput = async (id: string): Promise<OutputResult> => {
  const response = await fetch(diagnosticsApi.getGetDiagnosticProcessOutputUrl(id), {
    credentials: "same-origin",
    headers: { Accept: "text/plain" },
  });
  if (!response.ok) throw new OutputError(response.status);
  return {
    text: await response.text(),
    discarded: Number(response.headers.get("X-Diagnostic-Discarded-Lines") ?? 0),
    truncated: response.headers.get("X-Diagnostic-Truncated") === "true",
  };
};

// The retained lines that match the search, with their leading [timestamp] dropped on request.
const visibleOutput = (text: string, search: string, timestamps: boolean) => {
  const needle = search.trim().toLowerCase();
  return text
    .split("\n")
    .filter((line) => !needle || line.toLowerCase().includes(needle))
    .map((line) => (timestamps ? line : line.replace(/^\[[^\]]+\]\s?/, "")))
    .join("\n");
};

export { OutputError, readOutput, visibleOutput };
