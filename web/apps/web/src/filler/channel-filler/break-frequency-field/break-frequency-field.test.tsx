import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { RouterHarness } from "@/test/story-utils";
import { BreakFrequencyField } from "./break-frequency-field";

const renderField = (value: number | undefined, defaultValue: number | undefined, onChange = vi.fn()) => {
  renderUi(
    <RouterHarness
      content={
        <BreakFrequencyField value={value} defaultValue={defaultValue} disabled={false} onChange={onChange} />
      }
    />,
  );
  return onChange;
};

describe("BreakFrequencyField", () => {
  it("names a zero default as no breaks", async () => {
    renderField(undefined, 0);
    expect(await screen.findByText("Follow default (no breaks)")).toBeInTheDocument();
  });

  it("shows a saved custom frequency and reports whole-number edits only", async () => {
    const onChange = renderField(3, 1);
    const box = await screen.findByLabelText("Custom breaks per program hour");
    expect(box).toHaveValue("3");
    await userEvent.clear(box);
    await userEvent.type(box, "5");
    expect(onChange).toHaveBeenCalledTimes(1);
    expect(onChange).toHaveBeenLastCalledWith(5);
  });

  it("restores the saved value when the box is left empty", async () => {
    const onChange = renderField(3, 1);
    const box = await screen.findByLabelText("Custom breaks per program hour");
    await userEvent.clear(box);
    await userEvent.tab();
    expect(box).toHaveValue("3");
    expect(onChange).not.toHaveBeenCalled();
  });
});
