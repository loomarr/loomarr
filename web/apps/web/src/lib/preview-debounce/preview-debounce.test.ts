import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { afterPreviewSettles, PREVIEW_DEBOUNCE_MS } from "./preview-debounce";

describe("afterPreviewSettles", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("runs once the draft has settled for the preview debounce, not before", () => {
    const run = vi.fn();
    afterPreviewSettles(run);

    vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS - 1);
    expect(run).not.toHaveBeenCalled();

    vi.advanceTimersByTime(1);
    expect(run).toHaveBeenCalledTimes(1);
  });

  it("never runs once cancelled, as an effect cleanup cancels it when the draft changes again", () => {
    const run = vi.fn();
    const cancel = afterPreviewSettles(run);

    vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS - 1);
    cancel();
    vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS * 2);

    expect(run).not.toHaveBeenCalled();
  });
});
