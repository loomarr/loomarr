import { ScheduleFactDTOReason } from "@loomarr/api/models/scheduleFactDTOReason";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { TracePanel } from "./trace-panel";

const base = {
  version: 1,
  ordering: "shuffle" as const,
  seed: "s",
  windowMs: 0,
  windowIndex: 0,
  relaxations: [],
  truncated: false,
};

describe("TracePanel", () => {
  it("renders nothing when no decision was recorded", () => {
    renderUi(<TracePanel trace={{ ...base, factTotal: 0, recordedTotal: 0, facts: [] }} />);
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("explains each decision and says how many the bound omitted", async () => {
    renderUi(
      <TracePanel
        trace={{
          ...base,
          factTotal: 3,
          recordedTotal: 1,
          facts: [
            {
              stage: "placement",
              outcome: "selected",
              reason: ScheduleFactDTOReason.shuffle,
              cyclePosition: 0,
            },
          ],
        }}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /1 recorded decision/ }));
    expect(screen.getByText("2 additional decisions omitted by the trace bound.")).toBeInTheDocument();
    expect(screen.getByText("Placed by the deterministic shuffle · cycle slot 1")).toBeInTheDocument();
  });
});
