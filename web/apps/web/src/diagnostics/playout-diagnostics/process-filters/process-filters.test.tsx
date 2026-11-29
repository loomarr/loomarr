import { renderUi } from "@loomarr/test-support";
import { fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { DiagnosticsSearch } from "../../diagnostics-page";
import { ProcessFilters } from "./process-filters";

const filters: DiagnosticsSearch = {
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

describe("ProcessFilters", () => {
  it("reports an edited filter with the others kept", async () => {
    const onChange = vi.fn();
    renderUi(<ProcessFilters filters={filters} onChange={onChange} />);
    await userEvent.click(screen.getByText("More filters"));
    fireEvent.change(screen.getByRole("textbox", { name: "Process Job id" }), {
      target: { value: "job-9" },
    });
    expect(onChange).toHaveBeenCalledWith({ ...filters, processJobId: "job-9" });
  });
});
