import { LoomarrProvider } from "@loomarr/design-system";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { SpacingFields } from "./spacing-fields";

describe("SpacingFields", () => {
  it("writes the block cap on blur", async () => {
    const onChange = vi.fn();
    render(
      <LoomarrProvider theme="dark">
        <SpacingFields onChange={onChange} policy={{}} />
      </LoomarrProvider>,
    );
    await userEvent.type(screen.getByLabelText("Max from one series"), "3");
    await userEvent.tab();
    expect(onChange).toHaveBeenCalledWith({ separation: { blockMax: 3 } });
  });
});
