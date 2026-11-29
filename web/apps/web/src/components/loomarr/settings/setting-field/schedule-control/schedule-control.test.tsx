import type { SettingEntry } from "@loomarr/api/models/settingEntry";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ScheduleControl } from "./schedule-control";

const entry = { key: "k", presets: [{ value: "6h0m0s", label: "Every 6 hours" }] } as unknown as SettingEntry;
const props = { entry, onChange: vi.fn(), id: "s", label: "Schedule", invalid: false, pinned: false };

describe("ScheduleControl", () => {
  it("offers a custom interval only when the value is not a preset", () => {
    const { rerender } = renderUi(<ScheduleControl {...props} value="6h0m0s" />);
    expect(screen.queryByLabelText("Custom check interval")).not.toBeInTheDocument();
    rerender(<ScheduleControl {...props} value="7h0m0s" />);
    expect(screen.getByLabelText("Custom check interval")).toBeInTheDocument();
  });
});
