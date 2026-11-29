import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { PickRow } from "./pick-row";

const pick = {
  item: { name: "Kettle Kids", mediaType: "series" as const, tvdbId: 90000001, inLibrary: false },
  key: "series:tvdb:90000001",
  kind: "missing" as const,
};

describe("PickRow", () => {
  it("says an excluded title is not included and can be toggled back", async () => {
    const onToggle = vi.fn();
    renderUi(<PickRow pick={pick} included={false} editable onToggle={onToggle} />);
    expect(screen.getByText("Not included")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("checkbox", { name: "Include Kettle Kids" }));
    expect(onToggle).toHaveBeenCalled();
  });

  it("offers an Add action for a suggestion", async () => {
    const onAdd = vi.fn();
    renderUi(<PickRow pick={pick} included editable onAdd={onAdd} />);
    expect(screen.getByText("Not in your library")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Add Kettle Kids" }));
    expect(onAdd).toHaveBeenCalled();
  });
});
