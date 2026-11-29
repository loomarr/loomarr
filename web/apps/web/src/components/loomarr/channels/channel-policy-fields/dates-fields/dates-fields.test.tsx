import { LoomarrProvider } from "@loomarr/design-system";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { DatesFields } from "./dates-fields";

describe("DatesFields", () => {
  it("opens the separate date windows on request and returns to a single era", async () => {
    render(
      <LoomarrProvider theme="dark">
        <DatesFields onChange={vi.fn()} policy={{}} />
      </LoomarrProvider>,
    );
    await userEvent.click(screen.getByRole("button", { name: "Use separate date windows" }));
    expect(screen.getByText("Series premiere")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Use a single era" }));
    expect(screen.queryByText("Series premiere")).not.toBeInTheDocument();
  });
});
