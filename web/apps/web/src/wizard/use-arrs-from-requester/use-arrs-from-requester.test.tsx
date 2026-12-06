import { renderHookUi } from "@loomarr/test-support";
import { act, waitFor } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { describe, expect, it, vi } from "vitest";
import { server } from "@/test/msw/server";
import { useArrsFromRequester } from "./use-arrs-from-requester";

// The wiring: Seerr is asked once while an arr is missing, never when both are set, and a fill
// tells the step so it can look for the folders the arr names.
describe("useArrsFromRequester", () => {
  it("asks Seerr once while an arr is missing", async () => {
    let asks = 0;
    server.use(
      http.post("*/v1/setup/arrs-from-requester", () => {
        asks++;
        return HttpResponse.json({
          arrs: [{ app: "sonarr", url: "http://sonarr:8989", filled: true, reachable: true }],
        });
      }),
    );
    const onFilled = vi.fn();
    const { result, rerender } = renderHookUi(() => useArrsFromRequester({ missing: true, onFilled }));

    await waitFor(() => expect(result.current.filled).toHaveLength(1));
    rerender();
    expect(asks).toBe(1);
    expect(onFilled).toHaveBeenCalledTimes(1);
  });

  it("leaves Seerr alone when both are set", async () => {
    let asks = 0;
    server.use(
      http.post("*/v1/setup/arrs-from-requester", () => {
        asks++;
        return HttpResponse.json({ arrs: [] });
      }),
    );
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      renderHookUi(() => useArrsFromRequester({ missing: false }));
      await act(() => vi.advanceTimersByTimeAsync(1_000));
      expect(asks).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });
});
