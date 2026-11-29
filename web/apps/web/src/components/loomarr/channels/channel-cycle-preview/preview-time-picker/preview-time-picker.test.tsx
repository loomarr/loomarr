import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { PreviewTimePicker } from "./preview-time-picker";

describe("PreviewTimePicker", () => {
  it("shows the moment on the household's wall clock", () => {
    renderUi(
      <PreviewTimePicker at="2026-01-01T00:00:00Z" timeZone="Pacific/Auckland" onValueChange={vi.fn()} />,
    );
    expect(screen.getByLabelText("At")).toHaveValue("2026-01-01T13:00");
  });

  it("reports an empty moment for the Now quick pick", async () => {
    const onValueChange = vi.fn();
    renderUi(<PreviewTimePicker at="2026-01-01T00:00:00Z" onValueChange={onValueChange} />);
    await userEvent.click(screen.getByRole("button", { name: "Now" }));
    expect(onValueChange).toHaveBeenCalledWith("");
  });
});
