import { LoomarrProvider } from "@loomarr/design-system";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { PolicyField } from "./policy-field";

describe("PolicyField", () => {
  it("labels the control it is for", () => {
    render(
      <LoomarrProvider theme="dark">
        <PolicyField
          help="Some help."
          htmlFor="x"
          id="x"
          label="Play order"
          onReset={vi.fn()}
          overridden={false}
        >
          <input id="x" />
        </PolicyField>
      </LoomarrProvider>,
    );
    expect(screen.getByLabelText("Play order")).toBe(screen.getByRole("textbox"));
  });
});
