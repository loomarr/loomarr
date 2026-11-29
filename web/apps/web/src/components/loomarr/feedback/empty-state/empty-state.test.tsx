import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { EmptyState } from "./empty-state";

describe("EmptyState", () => {
  it("renders title, description and the single action", async () => {
    const onClick = vi.fn();
    renderUi(
      <EmptyState
        title="Dead air"
        description="Create your first channel."
        action={{ label: "New channel", onClick }}
      />,
    );
    expect(screen.getByText("Dead air")).toBeInTheDocument();
    expect(screen.getByText("Create your first channel.")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "New channel" }));
    expect(onClick).toHaveBeenCalledOnce();
  });

  it("titles in sentence case, not mono caps (#2783)", () => {
    renderUi(<EmptyState title="Dead air" />);
    const heading = screen.getByText("Dead air");
    for (let el: HTMLElement | null = heading; el; el = el.parentElement) {
      expect(getComputedStyle(el).textTransform).not.toBe("uppercase");
    }
    expect(getComputedStyle(heading).fontFamily).not.toMatch(/mono/i);
  });

  it("renders without an action", () => {
    renderUi(<EmptyState title="Queue's clear" />);
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
