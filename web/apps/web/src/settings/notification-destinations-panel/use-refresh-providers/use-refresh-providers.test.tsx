import * as notificationsApi from "@loomarr/api/endpoints/notifications";
import { createTestQueryClient, renderHookUi } from "@loomarr/test-support";
import { describe, expect, it, vi } from "vitest";
import { useRefreshProviders } from "./use-refresh-providers";

describe("useRefreshProviders", () => {
  it("invalidates the provider list and nothing else", async () => {
    const client = createTestQueryClient();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const { result } = renderHookUi(() => useRefreshProviders(), { queryClient: client });

    await result.current();

    expect(invalidate).toHaveBeenCalledTimes(1);
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: notificationsApi.getNotificationProvidersListQueryKey(),
    });
  });
});
