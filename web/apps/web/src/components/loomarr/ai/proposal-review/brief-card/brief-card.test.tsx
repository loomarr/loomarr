import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { BriefCard } from "./brief-card";

describe("BriefCard", () => {
  it("submits the trimmed description and returns to the quoted brief", async () => {
    const onSubmit = vi.fn();
    renderUi(<BriefCard intent={{ description: "action" }} canEdit disabled={false} onSubmit={onSubmit} />);
    await userEvent.click(screen.getByRole("button", { name: "Edit brief" }));
    const box = screen.getByRole("textbox", { name: "Channel brief" });
    await userEvent.clear(box);
    await userEvent.type(box, "  comedy  ");
    await userEvent.click(screen.getByRole("button", { name: "Update suggestions" }));
    expect(onSubmit).toHaveBeenCalledWith("comedy");
    expect(screen.getByText("“action”")).toBeInTheDocument();
  });

  it("offers no edit when the draft cannot be revised", () => {
    renderUi(<BriefCard intent={{ description: "action" }} canEdit={false} disabled={false} />);
    expect(screen.queryByRole("button", { name: "Edit brief" })).not.toBeInTheDocument();
  });
});
