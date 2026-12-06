import type { GuideAiring } from "@loomarr/api/models/guideAiring";
import { getChannelTimelineMockHandler } from "@loomarr/api/msw";
import { renderHookUi } from "@loomarr/test-support";
import { waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { server } from "@/test/msw/server";
import { useWatchTimeline } from "./use-watch-timeline";

describe("useWatchTimeline", () => {
  it("projects the server's clock forward from the read", async () => {
    server.use(getChannelTimelineMockHandler({ airings: [], serverNowMs: 5_000_000 }));
    const clock = vi.spyOn(Date, "now").mockReturnValue(1_000);

    const { result, rerender } = renderHookUi(() => useWatchTimeline("a", false));
    await waitFor(() => expect(result.current.serverNowMs).toBe(5_000_000));

    clock.mockReturnValue(3_000);
    rerender();
    expect(result.current.serverNowMs).toBe(5_002_000);
    clock.mockRestore();
  });

  it("reads again as the airing on now ends", async () => {
    let reads = 0;
    server.use(
      getChannelTimelineMockHandler(() => {
        reads += 1;
        const airings = [{ stopMs: 5_000_050 }] as unknown as GuideAiring[];
        return { airings: reads === 1 ? airings : [], serverNowMs: 5_000_000 };
      }),
    );

    renderHookUi(() => useWatchTimeline("a", false));

    await waitFor(() => expect(reads).toBe(2));
  });

  it("reads nothing for a paused channel", async () => {
    const read = vi.fn(() => ({ airings: [], serverNowMs: 1 }));
    server.use(getChannelTimelineMockHandler(read));

    const { result } = renderHookUi(() => useWatchTimeline("a", true));
    await new Promise((resolve) => setTimeout(resolve, 50));

    expect(read).not.toHaveBeenCalled();
    expect(result.current).toEqual({ airings: [], serverNowMs: undefined });
  });
});
