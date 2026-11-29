import { SettingKey } from "@loomarr/api/models/settingKey";
import { getSettingsListMockHandler } from "@loomarr/api/msw";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";
import { setting } from "@/test/fixtures/settings";
import { server } from "@/test/msw/server";
import { useBreakDefaults } from "./use-break-defaults";

const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    {children}
  </QueryClientProvider>
);

describe("useBreakDefaults", () => {
  it("reads the install's break defaults, giving spacing its seconds unit", async () => {
    server.use(
      getSettingsListMockHandler({
        features: {},
        settings: [
          setting({ key: SettingKey.FillerBreaksPerHour, value: "2" }),
          setting({ key: SettingKey.FillerCooldownSeconds, value: "3600" }),
          setting({ key: SettingKey.FillerHomeCountry, value: "US" }),
        ],
      }),
    );
    const { result } = renderHook(() => useBreakDefaults(), { wrapper });
    await waitFor(() => expect(result.current.breaksPerHour).toBe(2));
    expect(result.current.commercialSpacing).toBe("3600s");
    expect(result.current.homeCountry).toBe("US");
    expect(result.current.breakDuration).toBeUndefined();
  });
});
