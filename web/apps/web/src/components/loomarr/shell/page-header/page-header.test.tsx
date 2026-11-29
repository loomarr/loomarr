import { renderUi } from "@loomarr/test-support";
import { act, screen } from "@testing-library/react";
import { createRef } from "react";
import { describe, expect, it, vi } from "vitest";
import { PageHeader } from "./page-header";
import type { PageHeaderTitle } from "./page-header.type";

describe("PageHeader", () => {
  it("renders a single page title with optional explanatory copy", () => {
    const { rerender } = renderUi(<PageHeader title="Dashboard" />);
    expect(screen.getByRole("heading", { level: 1, name: "Dashboard" })).toBeInTheDocument();
    expect(screen.queryByText("Machine status at a glance.")).not.toBeInTheDocument();

    rerender(<PageHeader title="Dashboard" description="Machine status at a glance." />);
    expect(screen.getByText("Machine status at a glance.")).toBeInTheDocument();
  });

  it("takes focus without scrolling, and is focusable only while it holds it", () => {
    const title = createRef<PageHeaderTitle>();
    renderUi(<PageHeader title="Dashboard" titleRef={title} />);
    const heading = screen.getByRole("heading", { level: 1, name: "Dashboard" });
    expect(heading).not.toHaveAttribute("tabindex");
    const focus = vi.spyOn(heading, "focus");

    act(() => title.current?.focus());
    expect(document.activeElement).toBe(heading);
    expect(focus).toHaveBeenCalledWith({ preventScroll: true });
    // The amber look is drawn by the box around the heading.
    const ring = () => getComputedStyle(heading.parentElement as HTMLElement).outlineWidth;
    expect(ring()).toBe("2px");

    act(() => heading.blur());
    expect(heading).not.toHaveAttribute("tabindex");
    expect(ring()).toBe("0px");
  });

  it("keeps page-level actions inside the shared header", () => {
    renderUi(<PageHeader title="Channels" actions={<button type="button">Add a channel</button>} />);
    const header = screen.getByRole("banner");
    expect(header).toHaveAttribute("data-page-header");
    expect(header).toContainElement(screen.getByRole("button", { name: "Add a channel" }));
  });
});
