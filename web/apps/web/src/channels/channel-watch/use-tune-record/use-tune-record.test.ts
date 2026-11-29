import { renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { WatchPlayer } from "../../use-watch-player";
import { useTuneRecord } from "./use-tune-record";

describe("useTuneRecord", () => {
  it("records each channel once on its first frame, and keeps the frame held across a switch", () => {
    const onSettled = vi.fn();
    const { result, rerender } = renderHook(
      ({ status, id }: { status: WatchPlayer["status"]; id: string }) => useTuneRecord(status, id, onSettled),
      { initialProps: { status: "loading", id: "a" } },
    );
    expect(result.current).toBe(false);
    expect(onSettled).not.toHaveBeenCalled();

    rerender({ status: "playing", id: "a" });
    expect(result.current).toBe(true);
    rerender({ status: "loading", id: "a" });
    rerender({ status: "playing", id: "a" });
    expect(onSettled.mock.calls).toEqual([["a"]]);

    rerender({ status: "loading", id: "b" });
    expect(result.current).toBe(true);
    rerender({ status: "playing", id: "b" });
    expect(onSettled.mock.calls).toEqual([["a"], ["b"]]);
  });
});
