import { ExcludedItemDTOReason } from "@loomarr/api/models/excludedItemDTOReason";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ExcludedPanel } from "./excluded-panel";

describe("ExcludedPanel", () => {
  it("renders nothing when no title was refused", () => {
    renderUi(<ExcludedPanel excluded={{ overCeiling: 0, unrated: 0, items: [] }} />);
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("counts safety refusals while folded and explains each title when opened", async () => {
    renderUi(
      <ExcludedPanel
        excluded={{
          overCeiling: 1,
          unrated: 0,
          items: [{ key: "k", title: "Alien", reason: ExcludedItemDTOReason.over_ceiling }],
        }}
      />,
    );
    expect(screen.getByText("1 held back by the audience ceiling")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /1 title not airing/ }));
    expect(screen.getByText("Rated above this channel's audience ceiling")).toBeInTheDocument();
  });
});
