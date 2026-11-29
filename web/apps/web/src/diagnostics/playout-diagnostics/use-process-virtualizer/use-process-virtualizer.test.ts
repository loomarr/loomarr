import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useProcessVirtualizer } from "./use-process-virtualizer";

const run = (id: string) => ({
  id,
  purpose: "channel-segment",
  status: "running" as const,
  startedAt: 1_780_000_000_000,
  updatedAt: 1_780_000_001_000,
  outputBytes: 0,
  discardedLines: 0,
});

describe("useProcessVirtualizer", () => {
  it("sizes one fixed row per run and keeps its instance while the list is empty", () => {
    const { result, rerender } = renderHook(({ runs }) => useProcessVirtualizer(runs), {
      initialProps: { runs: [run("a"), run("b")] },
    });
    const { virtualizer } = result.current;
    expect(virtualizer.getTotalSize()).toBe(152);
    rerender({ runs: [] });
    expect(result.current.virtualizer).toBe(virtualizer);
    expect(virtualizer.getTotalSize()).toBe(0);
  });
});
