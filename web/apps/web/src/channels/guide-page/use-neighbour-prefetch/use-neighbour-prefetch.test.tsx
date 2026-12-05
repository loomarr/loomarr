import { getChannelGuideQueryOptions } from "@loomarr/api/endpoints/channels";
import { createTestQueryClient } from "@loomarr/test-support";
import { QueryClientProvider } from "@tanstack/react-query";
import { renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { guideWindow } from "../../guide-window";
import { useNeighbourPrefetch } from "./use-neighbour-prefetch";

const run = (enabled: boolean, dayOffset = 0) => {
  const client = createTestQueryClient();
  const prefetch = vi.spyOn(client, "prefetchQuery").mockResolvedValue(undefined);
  renderHook(
    () =>
      useNeighbourPrefetch({
        enabled,
        anchorMs: Date.UTC(2026, 6, 25, 20),
        dayOffset,
        hourShift: 0,
        windowMinutes: 240,
        startHour: null,
        timeZone: "UTC",
      }),
    {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    },
  );
  return prefetch;
};

describe("useNeighbourPrefetch", () => {
  it("warms an hour either side and the next day", () => {
    const warmed = run(true).mock.calls.map(([options]) => options.queryKey);
    const key = (hourShift: number, dayOffset: number) =>
      getChannelGuideQueryOptions(
        guideWindow({
          at: Date.UTC(2026, 6, 25, 20),
          windowMinutes: 240,
          startHour: null,
          timeZone: "UTC",
          hourShift,
          dayOffset,
        }),
      ).queryKey;
    expect(warmed).toEqual([key(-1, 0), key(1, 0), key(0, 1)]);
  });

  it("stops at the last forward day", () => {
    expect(run(true, 10_000)).toHaveBeenCalledTimes(2);
  });

  it("waits until the shown window has settled", () => {
    expect(run(false)).not.toHaveBeenCalled();
  });
});
