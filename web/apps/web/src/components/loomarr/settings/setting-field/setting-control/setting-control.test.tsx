import type { SettingEntry } from "@loomarr/api/models/settingEntry";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { SettingControl } from "./setting-control";

const props = { id: "s", label: "Thing", invalid: false, pinned: false };

describe("SettingControl", () => {
  it("renders a bool as a toggle that reports a string", async () => {
    const onChange = vi.fn();
    const entry = { key: "k", kind: "bool" } as unknown as SettingEntry;
    renderUi(<SettingControl {...props} entry={entry} onChange={onChange} value="false" />);
    await userEvent.click(screen.getByRole("checkbox", { name: "Thing" }));
    expect(onChange).toHaveBeenCalledWith("true");
  });

  it("names a registry unit beside a plain number", () => {
    const entry = { key: "k", kind: "int", unit: "GiB" } as unknown as SettingEntry;
    renderUi(<SettingControl {...props} entry={entry} onChange={vi.fn()} value="50" />);
    expect(screen.getByDisplayValue("50")).toBeInTheDocument();
    expect(screen.getByText("GiB")).toBeInTheDocument();
  });
});
