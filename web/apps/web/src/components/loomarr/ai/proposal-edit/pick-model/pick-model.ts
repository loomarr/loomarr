import type { ProposalItem } from "@loomarr/api/models/proposalItem";
import type { SearchCandidate } from "@loomarr/api/models/searchCandidate";
import { provisionKey } from "@loomarr/core/provision";
import type { Keyed, PickKind } from "./pick-model.type";

const mediaLabel = (item: ProposalItem) => (item.mediaType === "series" ? "Series" : "Movie");

const itemDetails = (item: ProposalItem) =>
  [mediaLabel(item), item.officialRating].filter(Boolean).join(" · ");

const stateLabel = (kind: PickKind, selected: boolean) => {
  switch (kind) {
    case "ready":
      return { text: "In your library", tone: "lock" as const };
    default:
      return selected
        ? { text: "Will be added", tone: "tune" as const }
        : { text: "Not in your library", tone: "neutral" as const };
  }
};

const seasonLabel = (item: ProposalItem) => {
  const lo = item.seasonMin ?? 0;
  const hi = item.seasonMax ?? 0;
  if (lo <= 0 && hi <= 0) return null;
  if (lo > 0 && hi > 0) return lo === hi ? `Season ${lo}` : `Seasons ${lo}–${hi}`;
  return lo > 0 ? `From season ${lo}` : `Through season ${hi}`;
};

const proposalItemFromCandidate = (candidate: SearchCandidate): ProposalItem => ({
  name: candidate.name,
  mediaType: candidate.mediaType,
  inLibrary: candidate.inLibrary,
  ...(candidate.libraryItemId ? { libraryItemId: candidate.libraryItemId } : {}),
  ...(candidate.year ? { year: candidate.year } : {}),
  ...(candidate.tmdbId ? { tmdbId: candidate.tmdbId } : {}),
  ...(candidate.tvdbId ? { tvdbId: candidate.tvdbId } : {}),
  ...(candidate.genres ? { genres: candidate.genres } : {}),
  ...(candidate.officialRating ? { officialRating: candidate.officialRating } : {}),
  ...(candidate.overview ? { overview: candidate.overview } : {}),
  ...(candidate.runtimeMinutes ? { runtimeMinutes: candidate.runtimeMinutes } : {}),
});

const toPick = (item: ProposalItem): Keyed => ({
  item,
  key: provisionKey(item),
  kind: item.inLibrary ? "ready" : "missing",
});

type PickInputs = {
  lineup: ProposalItem[];
  acquisitions: ProposalItem[];
  alternates: ProposalItem[];
  optionalSuggestions: ProposalItem[];
  dropped: string[];
  added: ProposalItem[];
};

// Splits the proposal into the titles on the channel and the ones still on offer. A title in the
// cumulative option pool stays on offer until the reviewer adds it, even if a revision picked it.
const buildPicks = ({
  lineup,
  acquisitions,
  alternates,
  optionalSuggestions,
  dropped,
  added,
}: PickInputs) => {
  const allPicks: Keyed[] = [
    ...lineup.map(toPick),
    ...acquisitions.map((item) => ({ item, key: provisionKey(item), kind: "missing" as const })),
  ];
  const optionalKeys = new Set(optionalSuggestions.map(provisionKey));
  const picks = allPicks.filter((pick) => !optionalKeys.has(pick.key));
  const addedKeys = new Set(added.map(provisionKey));
  const suggestionKeys = new Set<string>();
  const suggestions = [...optionalSuggestions.map(toPick), ...alternates.map(toPick)].filter((pick) => {
    if (addedKeys.has(pick.key) || (!optionalKeys.has(pick.key) && dropped.includes(pick.key))) return false;
    if (suggestionKeys.has(pick.key)) return false;
    suggestionKeys.add(pick.key);
    return true;
  });
  return { picks, suggestions, suggestionKeys };
};

type CollectionInputs = {
  members: SearchCandidate[];
  baseKeys: Set<string>;
  suggestionKeys: Set<string>;
  dropped: string[];
  added: ProposalItem[];
};

// The delta after adding collection members: a title the proposal already holds is restored
// rather than added twice, and one on offer is marked dropped so it leaves the suggestions.
const withCollectionMembers = ({ members, baseKeys, suggestionKeys, dropped, added }: CollectionInputs) => {
  let nextDropped = [...dropped];
  const nextAdded = [...added];
  const nextAddedKeys = new Set(nextAdded.map(provisionKey));
  for (const member of members) {
    const key = provisionKey(member);
    if (key === "") continue;
    if (baseKeys.has(key)) {
      nextDropped = nextDropped.filter((value) => value !== key);
      continue;
    }
    if (nextAddedKeys.has(key)) continue;
    if (suggestionKeys.has(key) && !nextDropped.includes(key)) nextDropped.push(key);
    nextAdded.push(proposalItemFromCandidate(member));
    nextAddedKeys.add(key);
  }
  return { dropped: nextDropped, added: nextAdded };
};

export { buildPicks, itemDetails, proposalItemFromCandidate, seasonLabel, stateLabel, withCollectionMembers };
