import type { SettingEntry } from "@loomarr/api/models/settingEntry";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { ProvenanceChips } from "./provenance-chips";

const entry = { key: "k", envPinnable: true, envVar: "FOO" } as unknown as SettingEntry;

describe("ProvenanceChips", () => {
  it("unlocks a pinned key from its padlock", async () => {
    const onEnvOverride = vi.fn();
    renderUi(<ProvenanceChips entry={entry} label="Thing" pinned onEnvOverride={onEnvOverride} />);
    await userEvent.click(screen.getByRole("button", { name: /Unlock Thing/ }));
    expect(onEnvOverride).toHaveBeenCalledWith(true);
  });

  it("states the lock without a button on a read-only surface", () => {
    renderUi(<ProvenanceChips entry={entry} label="Thing" pinned />);
    expect(screen.getByText("Set via environment")).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
