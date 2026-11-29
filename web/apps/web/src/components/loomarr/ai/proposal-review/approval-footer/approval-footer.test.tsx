import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { ApprovalFooter } from "./approval-footer";

const base = { actionable: true, selectedCount: 2, selectedMissing: 1, selfService: false, disabled: false };

describe("ApprovalFooter", () => {
  it("shows nothing without an approval to give", () => {
    renderUi(<ApprovalFooter {...base} />);
    expect(screen.queryByRole("button", { name: "Create channel" })).not.toBeInTheDocument();
  });

  it("passes an admin's reason with the denial", async () => {
    const onDeny = vi.fn();
    renderUi(<ApprovalFooter {...base} onApprove={vi.fn()} onDeny={onDeny} />);
    expect(screen.getByText("Loomarr will add 1 missing title.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Not approved" }));
    await userEvent.type(screen.getByRole("textbox"), "too many");
    await userEvent.click(screen.getByRole("button", { name: "Not approved" }));
    expect(onDeny).toHaveBeenCalledWith("too many");
  });

  it("discards a self-service draft without asking why", async () => {
    const onDeny = vi.fn();
    renderUi(<ApprovalFooter {...base} selfService onApprove={vi.fn()} onDeny={onDeny} />);
    await userEvent.click(screen.getByRole("button", { name: "Discard" }));
    expect(onDeny).toHaveBeenCalledWith();
  });
});
