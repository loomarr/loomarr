import { renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useCyclePreview } from "./use-cycle-preview";

const refetch = vi.fn();
const mutate = vi.fn();
const saved = vi.fn(() => ({ data: undefined, isLoading: true, error: null, refetch }));
vi.mock("@loomarr/api/endpoints/channels", () => ({
  usePreviewChannelCycle: () => saved(),
  usePreviewChannelProgramming: () => ({ data: undefined, isPending: false, error: null, mutate }),
}));

afterEach(() => {
  vi.useRealTimers();
  refetch.mockReset();
  mutate.mockReset();
});

describe("useCyclePreview", () => {
  it("reads the saved schedule and retries it by refetching", () => {
    const { result } = renderHook(() => useCyclePreview("c1", "", undefined));
    expect(result.current.isLoading).toBe(true);
    result.current.retry();
    expect(refetch).toHaveBeenCalled();
    expect(mutate).not.toHaveBeenCalled();
  });

  it("posts a draft once it settles", () => {
    vi.useFakeTimers();
    const policy = {};
    renderHook(() => useCyclePreview("c1", "2026-01-01T00:00:00Z", policy));
    expect(mutate).not.toHaveBeenCalled();
    vi.advanceTimersByTime(300);
    expect(mutate).toHaveBeenCalledWith({
      id: "c1",
      params: { at: "2026-01-01T00:00:00Z" },
      data: { policy },
    });
  });
});
