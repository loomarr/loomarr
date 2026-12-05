import { createTestQueryClient, renderUi } from "@loomarr/test-support";
import { QueryClientProvider } from "@tanstack/react-query";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { TitleAdder } from "./title-adder";

const renderAdder = (editable: boolean) =>
  renderUi(
    <QueryClientProvider client={createTestQueryClient()}>
      <TitleAdder editable={editable} existingKeys={new Set()} onAdd={vi.fn()} />
    </QueryClientProvider>,
  );

describe("TitleAdder", () => {
  it("shows nothing when the review is read-only", () => {
    renderAdder(false);
    expect(screen.queryByRole("button", { name: "Add title" })).not.toBeInTheDocument();
  });

  it("opens the search and closes it on Cancel", async () => {
    renderAdder(true);
    await userEvent.click(screen.getByRole("button", { name: "Add title" }));
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.getByRole("button", { name: "Add title" })).toBeInTheDocument();
  });
});
