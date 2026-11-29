import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { useNeighbourPrefetch } from "./use-neighbour-prefetch";

const run = (enabled: boolean, dayOffset = 0) => {
  const client = new QueryClient();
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
    expect(run(true)).toHaveBeenCalledTimes(3);
  });

  it("stops at the last forward day", () => {
    expect(run(true, 10_000)).toHaveBeenCalledTimes(2);
  });

  it("waits until the shown window has settled", () => {
    expect(run(false)).not.toHaveBeenCalled();
  });
});
