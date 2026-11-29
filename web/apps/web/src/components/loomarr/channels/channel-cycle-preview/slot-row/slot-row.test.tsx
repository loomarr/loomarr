import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { SlotRow } from "./slot-row";

describe("SlotRow", () => {
  it("names the show and episode number ahead of an episode title", () => {
    renderUi(
      <ul>
        <SlotRow
          index={0}
          showTitle="Bluey"
          slot={{ kind: "program", title: "Grandad", season: 1, episode: 5 }}
        />
      </ul>,
    );
    expect(screen.getByRole("listitem")).toHaveTextContent("1BlueyS1E5—Grandad");
  });

  it("omits the prefix for a movie and marks a pending slot as coming soon", () => {
    renderUi(
      <ul>
        <SlotRow index={1} showTitle="Shrek" slot={{ kind: "pending", title: "Shrek" }} />
      </ul>,
    );
    expect(screen.getByRole("listitem")).toHaveTextContent(/^2Shrek\(coming soon\)$/);
  });

  it("renders a break as a labelled divider", () => {
    renderUi(
      <ul>
        <SlotRow index={0} slot={{ kind: "break" }} />
      </ul>,
    );
    expect(screen.getByRole("listitem", { name: "Commercial break" })).toBeInTheDocument();
  });
});
