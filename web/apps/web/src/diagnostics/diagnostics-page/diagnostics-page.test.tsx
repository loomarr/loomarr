import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { DiagnosticsPage, type DiagnosticsSearch } from "./diagnostics-page";

const search: DiagnosticsSearch = {
  view: "process",
  range: "1h",
  order: "newest",
  level: "all",
  source: "all",
  subsystem: "",
  text: "",
  processRange: "1h",
  processStatus: "all",
  processPurpose: "",
  processChannelId: "",
  processJobId: "",
};

describe("DiagnosticsPage", () => {
  // #3404: visually-hidden text is absolutely positioned; an unpositioned scroller lets it stretch
  // the document. jsdom cannot measure scrollHeight, so the structural cause is pinned.
  it("keeps its scroller positioned so hidden text stays inside it", () => {
    renderUi(<DiagnosticsPage search={search} onSearchChange={vi.fn()} playout={<p>x</p>} />);
    expect(screen.getByTestId("diagnostics-scroller").style.position).toBe("relative");
  });

  it("uses the site navigation treatment for all three operator views", async () => {
    const onSearchChange = vi.fn();
    renderUi(
      <DiagnosticsPage
        search={search}
        onSearchChange={onSearchChange}
        playout={<p>Live Process evidence</p>}
      />,
    );

    expect(screen.getByRole("heading", { name: "Diagnostics" })).toBeInTheDocument();
    expect(screen.getByText("Live Process evidence")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Back to Logs" })).not.toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "Diagnostics views" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Logs" })).not.toHaveAttribute("aria-current");
    const processes = screen.getByRole("button", { name: "Media processes" });
    // The current view is NavTabs' neutral pill (#1909 Q1): amber is focus or the primary action.
    expect(processes).toHaveAttribute("aria-current", "page");
    expect(processes.style.backgroundColor).toBe("var(--surfaceElevated)");
    expect(screen.getByRole("button", { name: "Logs" }).style.backgroundColor).toBe("transparent");

    await userEvent.click(screen.getByRole("button", { name: "Logs" }));
    expect(onSearchChange).toHaveBeenCalledWith({ ...search, view: "logs", processId: undefined });
  });
});
