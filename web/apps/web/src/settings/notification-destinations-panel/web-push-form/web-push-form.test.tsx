import type { NotificationProviderTypeDTO } from "@loomarr/api/models/notificationProviderTypeDTO";
import { renderUi } from "@loomarr/test-support";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { WebPushForm } from "./web-push-form";

const definition: NotificationProviderTypeDTO = {
  type: "web_push",
  name: "Browser Push",
  memberOwned: true,
  events: ["proposal_approved", "channel_live"],
  fields: [],
};

const draw = (props: Partial<Parameters<typeof WebPushForm>[0]> = {}) => {
  const onSave = vi.fn().mockResolvedValue(undefined);
  renderUi(
    <WebPushForm definition={definition} onCancel={vi.fn()} onSave={onSave} pending={false} {...props} />,
  );
  return { onSave };
};

afterEach(() => {
  Reflect.deleteProperty(navigator, "serviceWorker");
  vi.unstubAllGlobals();
});

describe("WebPushForm", () => {
  it("says it asks the browser for permission only when it is enabled", () => {
    draw();
    expect(screen.getByRole("heading", { name: "Add Browser Push" })).toBeInTheDocument();
    expect(screen.getByText(/asks this browser for permission only when you enable it/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Enable this browser" })).toBeInTheDocument();
  });

  it("explains that the browser cannot do it, and saves nothing, when push is unsupported", async () => {
    const { onSave } = draw({ publicKey: "B".repeat(87) });
    await userEvent.click(screen.getByRole("checkbox", { name: "Proposal Approved" }));

    await userEvent.click(screen.getByRole("button", { name: "Enable this browser" }));

    expect(await screen.findByRole("status")).toHaveTextContent(
      /not available in this browser or connection/,
    );
    expect(onSave).not.toHaveBeenCalled();
  });

  it("raises an alert when enabling this browser fails", async () => {
    vi.stubGlobal("Notification", { permission: "granted" });
    vi.stubGlobal("PushManager", vi.fn());
    Object.defineProperty(navigator, "serviceWorker", {
      configurable: true,
      value: { register: vi.fn().mockRejectedValue(new Error("blocked")) },
    });
    const { onSave } = draw({ publicKey: "B".repeat(87) });
    await userEvent.click(screen.getByRole("checkbox", { name: "Proposal Approved" }));

    await userEvent.click(screen.getByRole("button", { name: "Enable this browser" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/could not enable notifications/);
    expect(onSave).not.toHaveBeenCalled();
  });

  it("saves an existing browser's label and events without touching the browser", async () => {
    const provider = {
      id: "p1",
      type: "web_push",
      label: "Kitchen laptop",
      events: ["channel_live"],
      enabled: true,
      settings: [],
      createdAt: "2026-08-31T18:00:00Z",
      updatedAt: "2026-08-31T18:00:00Z",
    };
    const { onSave } = draw({ provider });
    expect(screen.getByRole("heading", { name: "Edit Kitchen laptop" })).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Save provider" }));

    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith({
        label: "Kitchen laptop",
        events: ["channel_live"],
        enabled: true,
        settings: {},
      }),
    );
  });
});
