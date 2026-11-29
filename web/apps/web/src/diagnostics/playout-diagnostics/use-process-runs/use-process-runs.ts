import * as diagnosticsApi from "@loomarr/api/endpoints/diagnostics";
import type { ListDiagnosticProcessesParams } from "@loomarr/api/models/listDiagnosticProcessesParams";
import { ListDiagnosticProcessesStatus } from "@loomarr/api/models/listDiagnosticProcessesStatus";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import type { DiagnosticsSearch } from "../../diagnostics-page";

const RANGE_MS = { "1h": 3_600_000, "6h": 21_600_000, "24h": 86_400_000 } as const;

const processParams = (
  filters: DiagnosticsSearch,
  cursor: string | undefined,
  now: number,
): ListDiagnosticProcessesParams => ({
  from: now - RANGE_MS[filters.processRange],
  to: now,
  limit: 50,
  ...(cursor ? { cursor } : {}),
  ...(filters.processStatus === "all"
    ? {}
    : { status: ListDiagnosticProcessesStatus[filters.processStatus] }),
  ...(filters.processPurpose.trim() ? { purpose: filters.processPurpose.trim() } : {}),
  ...(filters.processChannelId.trim() ? { channelId: filters.processChannelId.trim() } : {}),
  ...(filters.processJobId.trim() ? { jobId: filters.processJobId.trim() } : {}),
});

// The page of media processes the filters select, and the cursor stack that pages through it.
const useProcessRuns = (filters: DiagnosticsSearch) => {
  const [cursorStack, setCursorStack] = useState<string[]>([]);
  const cursor = cursorStack.at(-1);
  // Keyed by the list's URL, so its `diagnostic_processes` frame reads it again (#3352); the
  // window is not in the key because each read ends it at that read's now.
  const query = useQuery({
    queryKey: [
      ...diagnosticsApi.getListDiagnosticProcessesQueryKey(),
      {
        range: filters.processRange,
        status: filters.processStatus,
        purpose: filters.processPurpose,
        channelId: filters.processChannelId,
        jobId: filters.processJobId,
        cursor,
      },
    ],
    queryFn: ({ signal }) =>
      diagnosticsApi.listDiagnosticProcesses(processParams(filters, cursor, Date.now()), { signal }),
    retry: false,
  });
  const body = query.data?.status === 200 ? query.data.data : undefined;
  return {
    query,
    runs: body?.items ?? [],
    page: cursorStack.length + 1,
    canGoNewer: cursorStack.length > 0,
    canGoOlder: Boolean(body?.nextCursor),
    newer: () => setCursorStack((stack) => stack.slice(0, -1)),
    older: () => body?.nextCursor && setCursorStack((stack) => [...stack, body.nextCursor ?? ""]),
    firstPage: () => setCursorStack([]),
  };
};

export { processParams, useProcessRuns };
