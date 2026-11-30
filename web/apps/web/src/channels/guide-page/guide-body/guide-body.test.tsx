import { LoomarrProvider } from "@loomarr/design-system";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { GuideBody } from "./guide-body";

const navigate = vi.fn();
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => navigate,
}));

const renderBody = (isAdmin: boolean) =>
  render(
    <LoomarrProvider theme="dark">
      <GuideBody
        focusRequest={0}
        isAdmin={isAdmin}
        isEmpty
        isPlaceholderData={false}
        layout={undefined}
        myChannels={undefined}
        nowMs={0}
        nowNextView
        onSelect={vi.fn()}
        phoneWidth={false}
        selected={undefined}
      />
    </LoomarrProvider>,
  );

describe("GuideBody", () => {
  it("offers an admin to add a channel on an empty guide", async () => {
    renderBody(true);
    expect(screen.getByText("Dead air")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Add a channel" }));
    expect(navigate).toHaveBeenCalledWith({ to: "/requests/new" });
  });

  it("words the action as a request for a member", () => {
    renderBody(false);
    expect(screen.getByRole("button", { name: "Request a channel" })).toBeInTheDocument();
  });
});
