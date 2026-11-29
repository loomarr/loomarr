import type { ProposalItem } from "@loomarr/api/models/proposalItem";
import { provisionKey } from "@loomarr/core/provision";
import { describe, expect, it } from "vitest";
import { buildPicks, seasonLabel, withCollectionMembers } from "./pick-model";

const film = (tmdbId: number, inLibrary = true): ProposalItem => ({
  name: `Film ${tmdbId}`,
  mediaType: "movie",
  tmdbId,
  inLibrary,
});

describe("pick model", () => {
  it("keeps option-pool titles on offer, once, even when a revision picked them", () => {
    const { picks, suggestions } = buildPicks({
      lineup: [film(1), film(2)],
      acquisitions: [film(3, false)],
      alternates: [film(2)],
      optionalSuggestions: [film(2)],
      dropped: [],
      added: [],
    });
    expect(picks.map((pick) => [pick.item.tmdbId, pick.kind])).toEqual([
      [1, "ready"],
      [3, "missing"],
    ]);
    expect(suggestions.map((pick) => pick.item.tmdbId)).toEqual([2]);
  });

  it("restores a proposed title and adds an unproposed one", () => {
    const base = provisionKey(film(1));
    const result = withCollectionMembers({
      members: [film(1), film(4)],
      baseKeys: new Set([base]),
      suggestionKeys: new Set(),
      dropped: [base],
      added: [],
    });
    expect(result.dropped).toEqual([]);
    expect(result.added.map((item) => item.tmdbId)).toEqual([4]);
  });

  it("words a season range", () => {
    expect(seasonLabel(film(1))).toBeNull();
    expect(seasonLabel({ ...film(1), seasonMin: 2, seasonMax: 2 })).toBe("Season 2");
    expect(seasonLabel({ ...film(1), seasonMax: 3 })).toBe("Through season 3");
  });
});
