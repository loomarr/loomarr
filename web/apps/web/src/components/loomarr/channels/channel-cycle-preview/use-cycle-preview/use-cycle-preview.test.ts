import type { ChannelPolicy } from "@loomarr/api/models/channelPolicy";
import { renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { PREVIEW_DEBOUNCE_MS } from "@/lib/preview-debounce";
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
  it("reads the saved schedule, retries it by refetching, and never posts a draft", () => {
    vi.useFakeTimers();
    const { result } = renderHook(() => useCyclePreview("c1", "", undefined));
    expect(result.current.isLoading).toBe(true);
    result.current.retry();
    expect(refetch).toHaveBeenCalled();
    vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS);
    expect(mutate).not.toHaveBeenCalled();
  });

  it("posts a draft once it settles", () => {
    vi.useFakeTimers();
    const policy = {};
    renderHook(() => useCyclePreview("c1", "2026-01-01T00:00:00Z", policy));
    vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS - 1);
    expect(mutate).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(mutate).toHaveBeenCalledWith({
      id: "c1",
      params: { at: "2026-01-01T00:00:00Z" },
      data: { policy },
    });
  });

  it("posts only the settled draft when the draft changes inside the window", () => {
    vi.useFakeTimers();
    const first: ChannelPolicy = { breaksPerHour: 1 };
    const second: ChannelPolicy = { breaksPerHour: 2 };
    const { rerender } = renderHook(({ policy }) => useCyclePreview("c1", "", policy), {
      initialProps: { policy: first },
    });
    vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS - 1);
    rerender({ policy: second });
    vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS);
    expect(mutate).toHaveBeenCalledTimes(1);
    expect(mutate).toHaveBeenCalledWith({ id: "c1", params: undefined, data: { policy: second } });
  });
});
