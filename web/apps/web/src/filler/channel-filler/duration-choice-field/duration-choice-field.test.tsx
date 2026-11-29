import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { BREAK_LENGTH, COMMERCIAL_SPACING, DurationChoiceField } from "./duration-choice-field";

describe("DurationChoiceField", () => {
  it("names the inherited default and shows no custom box while following it", () => {
    renderUi(
      <DurationChoiceField
        choice={COMMERCIAL_SPACING}
        value={undefined}
        defaultValue="21600s"
        disabled={false}
        onChange={vi.fn()}
      />,
    );
    expect(screen.getByText("Follow default (6 hours)")).toBeInTheDocument();
    expect(screen.queryByLabelText(COMMERCIAL_SPACING.customAriaLabel)).not.toBeInTheDocument();
  });

  it("reads a saved duration in the field's unit and reports edits with its suffix", async () => {
    const onChange = vi.fn();
    renderUi(
      <DurationChoiceField
        choice={BREAK_LENGTH}
        value="3m0s"
        defaultValue="2m0s"
        disabled={false}
        onChange={onChange}
      />,
    );
    const box = screen.getByLabelText(BREAK_LENGTH.customAriaLabel);
    expect(box).toHaveValue("3");
    await userEvent.clear(box);
    await userEvent.type(box, "4");
    expect(onChange).toHaveBeenLastCalledWith("4m");
  });

  it("restores the saved value when the box is left below the minimum", async () => {
    const onChange = vi.fn();
    renderUi(
      <DurationChoiceField
        choice={BREAK_LENGTH}
        value="3m0s"
        defaultValue="2m0s"
        disabled={false}
        onChange={onChange}
      />,
    );
    const box = screen.getByLabelText(BREAK_LENGTH.customAriaLabel);
    await userEvent.clear(box);
    await userEvent.tab();
    expect(box).toHaveValue("3");
    expect(onChange).not.toHaveBeenCalled();
  });
});
