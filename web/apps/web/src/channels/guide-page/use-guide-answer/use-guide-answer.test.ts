import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useGuideAnswer } from "./use-guide-answer";

const pending = { answered: undefined, error: null, isSuccess: false, isPlaceholderData: false };

describe("useGuideAnswer", () => {
  it("keeps the last answered window under the notice until a window answers", () => {
    const { result, rerender } = renderHook((props) => useGuideAnswer<string>(props), {
      initialProps: { ...pending, answered: "first", isSuccess: true } as Parameters<
        typeof useGuideAnswer<string>
      >[0],
    });
    rerender({ ...pending, error: new Error("down") });
    expect(result.current).toMatchObject({ body: "first", noticeUp: true, showingEarlierWindow: true });
    rerender(pending);
    expect(result.current.noticeUp).toBe(true);
    rerender({ ...pending, answered: "second", isSuccess: true });
    expect(result.current).toMatchObject({ body: "second", noticeUp: false, firstFailed: false });
  });

  it("holds the first error through its retry when nothing ever answered", () => {
    const error = new Error("down");
    const { result, rerender } = renderHook((props) => useGuideAnswer<string>(props), {
      initialProps: { ...pending, error } as Parameters<typeof useGuideAnswer<string>>[0],
    });
    rerender(pending);
    expect(result.current).toMatchObject({ firstFailed: true, firstError: error });
  });
});
