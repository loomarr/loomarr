import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { DraftApplyBar } from "./draft-apply-bar";

describe("DraftApplyBar", () => {
  it("applies and discards the draft", async () => {
    const onApply = vi.fn();
    const onDiscard = vi.fn();
    renderUi(<DraftApplyBar isApplying={false} onApply={onApply} onDiscard={onDiscard} />);
    await userEvent.click(screen.getByRole("button", { name: "Apply filler" }));
    await userEvent.click(screen.getByRole("button", { name: "Discard" }));
    expect(onApply).toHaveBeenCalledTimes(1);
    expect(onDiscard).toHaveBeenCalledTimes(1);
  });

  it("blocks both actions while applying", () => {
    renderUi(<DraftApplyBar isApplying onApply={vi.fn()} onDiscard={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Applying…" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Discard" })).toBeDisabled();
  });
});
