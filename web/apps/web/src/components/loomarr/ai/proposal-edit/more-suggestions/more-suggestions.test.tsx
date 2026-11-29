import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { MoreSuggestions } from "./more-suggestions";

const pick = {
  item: { name: "Lemon Tree Heist", mediaType: "movie" as const, tmdbId: 90000001, inLibrary: false },
  key: "movie:tmdb:90000001",
  kind: "missing" as const,
};

describe("MoreSuggestions", () => {
  it("counts the options and adds the one chosen", async () => {
    const onAdd = vi.fn();
    renderUi(<MoreSuggestions suggestions={[pick]} editable findingMore={false} onAdd={onAdd} />);
    expect(screen.getByText("1 option")).toBeInTheDocument();
    await userEvent.click(screen.getByText("More suggestions"));
    await userEvent.click(screen.getByRole("button", { name: "Add Lemon Tree Heist" }));
    expect(onAdd).toHaveBeenCalledWith(pick);
    expect(screen.queryByRole("button", { name: /Find/ })).not.toBeInTheDocument();
  });
});
