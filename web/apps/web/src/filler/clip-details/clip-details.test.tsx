import type { ClipDTO } from "@loomarr/api/models/clipDTO";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ClipDetails } from "./clip-details";

const clip: ClipDTO = {
  hash: "detail-clip",
  name: "Candy commercial",
  role: "commercial",
  durationMs: 30000,
  tagged: false,
  needsDetails: true,
  playCount: 0,
  playsCounted: true,
};

describe("ClipDetails", () => {
  it("does not load or reveal held media until an explicit preview gesture", async () => {
    const { container, rerender } = renderUi(<ClipDetails clip={{ ...clip, held: true }} />);
    expect(container.querySelector("video")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Preview clip" }));
    expect(container.querySelector("video")).toBeInTheDocument();
    rerender(<ClipDetails clip={{ ...clip, held: true, hash: "another-held-clip" }} />);
    expect(container.querySelector("video")).toBeNull();
    expect(screen.queryByText(/Channels choose clips/)).not.toBeInTheDocument();
  });

  it("shows known facts and the exact original item, not a guessed source URL", () => {
    renderUi(
      <ClipDetails
        clip={{
          ...clip,
          era: 1977,
          audience: "kids",
          brand: "Twirlpop",
          assertedTags: ["candy"],
          source: "classic-ads",
          sourceUrl: "https://archive.org/details/exact-item",
        }}
      />,
    );
    expect(screen.getByText("1977")).toBeInTheDocument();
    expect(screen.getByText("Twirlpop")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "View original" })).toHaveAttribute(
      "href",
      "https://archive.org/details/exact-item",
    );
    expect(screen.queryByRole("button", { name: "Edit details" })).not.toBeInTheDocument();
  });

  it("prints topics and the country in words, not slugs and codes", () => {
    renderUi(
      <ClipDetails
        clip={{
          ...clip,
          assertedTags: ["family-cue", "fast_food"],
          country: "CA",
          geographicScope: "national",
        }}
      />,
    );
    expect(screen.getByText("Family cue, Fast food")).toBeInTheDocument();
    expect(screen.getByText("Canada · National")).toBeInTheDocument();
  });

  it("shows the registered source label instead of its canonical storage key", () => {
    renderUi(
      <ClipDetails
        clip={{
          ...clip,
          source: "youtube:https://www.youtube.com/channel/UC123/videos",
          sourceLabel: "Friendly Channel",
        }}
      />,
    );
    expect(screen.getByText("Friendly Channel")).toBeInTheDocument();
    expect(
      screen.queryByText("youtube:https://www.youtube.com/channel/UC123/videos"),
    ).not.toBeInTheDocument();
  });

  it("keeps unknown optional facts quiet and does not infer home location", () => {
    renderUi(<ClipDetails clip={{ ...clip, role: "unclassified", source: "filler-dir" }} />);
    expect(screen.getByText("Your clip folder")).toBeInTheDocument();
    expect(
      screen.queryByText(/Unclassified|Untagged|Geography unknown|review required/i),
    ).not.toBeInTheDocument();
    expect(screen.queryByText("Location")).not.toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it.each([
    "javascript:alert(1)",
    "https://secret:password@archive.org/details/reel",
    "file:///private/movie",
    "not-a-url",
  ])("does not link an unsafe or absent source: %s", (sourceUrl) => {
    renderUi(<ClipDetails clip={{ ...clip, source: "classic", sourceUrl }} />);
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByText("Imported source")).toBeInTheDocument();
  });

  it("does not describe preview playback as an airing", () => {
    renderUi(<ClipDetails clip={{ ...clip, playsCounted: false }} />);
    expect(screen.getByText("Airings aren't counted on this setup")).toBeInTheDocument();
    expect(screen.queryByText("Never aired")).not.toBeInTheDocument();
  });

  it.each([
    ["adding_details", "Adding details", "checking this clip in the background"],
    ["details_limited", "Details limited", "couldn't be confirmed"],
  ] as const)("renders the server-owned %s state without making it a task", (state, title, detail) => {
    renderUi(<ClipDetails clip={{ ...clip, enrichment: { state } }} />);
    expect(screen.getByText(title)).toBeInTheDocument();
    expect(screen.getByText(new RegExp(detail, "i"))).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /fix|retry|review/i })).not.toBeInTheDocument();
  });

  it("keeps a complete enrichment state quiet", () => {
    renderUi(<ClipDetails clip={{ ...clip, enrichment: { state: "complete" } }} />);
    expect(screen.queryByText(/Adding details|Details limited/)).not.toBeInTheDocument();
  });

  it("labels researched campaign context as likely and links its evidence", () => {
    renderUi(
      <ClipDetails
        clip={{
          ...clip,
          contextSuggestion: {
            decade: 1970,
            countryCode: "US",
            country: "United States",
            confidence: 70,
            explanation: "The campaign debuted then; this exact cut is not proven.",
            sources: [{ title: "Twirlpop", url: "https://en.wikipedia.org/wiki/Twirlpop" }],
          },
        }}
      />,
    );
    expect(screen.getByText("Year")).toBeInTheDocument();
    expect(screen.getByText("1970s · Likely")).toBeInTheDocument();
    expect(screen.getByText("Location")).toBeInTheDocument();
    expect(screen.getByText("United States · Likely")).toBeInTheDocument();
    expect(screen.getByText("Context")).toBeInTheDocument();
    expect(screen.getByText("The campaign debuted then; this exact cut is not proven.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Twirlpop/ })).toHaveAttribute(
      "href",
      "https://en.wikipedia.org/wiki/Twirlpop",
    );
    expect(screen.queryByText(/Background context, not confirmed/i)).not.toBeInTheDocument();
  });

  // #2323: a guess from the picture is an uncited observation. It reads as likely, says why,
  // and links nothing.
  it("shows an uncited era guess as likely with its reason and no links", () => {
    const explanation = "Guessed from the picture. No year appears on screen, so it isn't confirmed.";
    renderUi(
      <ClipDetails
        clip={{ ...clip, era: 0, contextSuggestion: { year: 1985, confidence: 0, explanation, sources: [] } }}
      />,
    );
    expect(screen.getByText("1985 · Likely")).toBeInTheDocument();
    expect(screen.getByText(explanation)).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });
});
