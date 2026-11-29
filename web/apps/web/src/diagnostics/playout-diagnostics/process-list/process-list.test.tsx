import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { useProcessVirtualizer } from "../use-process-virtualizer";
import { ProcessList } from "./process-list";

const run = (id: string) => ({
  id,
  purpose: `purpose-${id}`,
  status: "failed" as const,
  startedAt: 1_780_000_000_000,
  updatedAt: 1_780_000_001_000,
  outputBytes: 0,
  discardedLines: 0,
});

const runs = [run("a"), run("b")];

const Harness = ({ onSelect }: { onSelect: (id: string) => void }) => (
  <ProcessList {...useProcessVirtualizer(runs)} runs={runs} selectedId="a" onSelect={onSelect} />
);

describe("ProcessList", () => {
  it("marks the selected run and reports the one pressed", async () => {
    const onSelect = vi.fn();
    renderUi(<Harness onSelect={onSelect} />);
    expect(screen.getByRole("button", { name: /purpose-a/ })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(screen.getByRole("button", { name: /purpose-b/ }));
    expect(onSelect).toHaveBeenCalledWith("b");
  });
});
