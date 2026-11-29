import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { AmountBox } from "./amount-box";

describe("AmountBox", () => {
  it("shows the value and reports typed text", async () => {
    const onChangeText = vi.fn();
    renderUi(<AmountBox accessibilityLabel="Minutes" onChangeText={onChangeText} value="2" />);
    const input = screen.getByLabelText("Minutes");
    expect(input).toHaveValue("2");
    await userEvent.type(input, "5");
    expect(onChangeText).toHaveBeenLastCalledWith("25");
  });
});
