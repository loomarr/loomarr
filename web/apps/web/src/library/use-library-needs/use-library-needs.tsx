import * as libraryApi from "@loomarr/api/endpoints/library";
import type { LibraryCandidateDTO } from "@loomarr/api/models/libraryCandidateDTO";
import type { LibraryNeedDTO } from "@loomarr/api/models/libraryNeedDTO";
import type { LibraryOrderNeedDTO } from "@loomarr/api/models/libraryOrderNeedDTO";
import type { LibraryProblemDTO } from "@loomarr/api/models/libraryProblemDTO";
import { unwrap } from "@loomarr/api/unwrap";
import type {
  LibraryNeed,
  LibraryNeedCandidate,
  LibraryNeedSearch,
  LibraryNeedsAnswers,
  LibraryOrderNeed,
  LibraryProblem,
} from "@loomarr/ui";
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useMemo } from "react";
import { ServedImage } from "@/components/loomarr/served-image";

// NEEDS YOU (#2151 decision 27): the titles Loomarr can't tell what they are, with its guesses, and
// the household's answers. An answer refreshes the list, the status (its count is the nav badge) and
// the titles, since a linked title joins the shelf under its new name and an ignored one leaves it.

const THUMB_SIZES = "144px";
// A Needs you card draws its frame at most 192px wide.
const FRAME_SIZES = "192px";

// A title that needs a look (decision 24): Needs you words it from these counts.
const problemOf = (p: LibraryProblemDTO): LibraryProblem => ({
  id: p.item.id,
  kind: p.item.kind,
  name: p.item.name,
  year: p.item.year,
  homeVideo: p.item.homeVideo,
  poster: p.item.poster ? <ServedImage alt="" image={p.item.poster} sizes={THUMB_SIZES} /> : undefined,
  // Needs you is admin-only, and an admin's titles always carry the count.
  unplayable: p.item.unplayable ?? 0,
  extraCopies: p.item.extraCopies ?? 0,
  brokenCopies: p.item.brokenCopies,
  extraBytes: p.extraBytes,
});

const candidateOf = (c: LibraryCandidateDTO): LibraryNeedCandidate => ({
  externalId: c.externalId,
  kind: c.kind,
  name: c.name,
  year: c.year,
  overview: c.overview,
  poster: c.poster ? <ServedImage alt="" image={c.poster} sizes={THUMB_SIZES} /> : undefined,
  nameMatches: c.nameMatches,
  yearMatches: c.yearMatches,
  lengthMatches: c.lengthMatches,
  episodesMatches: c.episodesMatches,
});

// A show whose files don't say which of TMDB's orders they follow (#2151 decision 53).
const orderNeedOf = (o: LibraryOrderNeedDTO): LibraryOrderNeed => ({
  id: o.item.id,
  name: o.item.name,
  year: o.item.year,
  poster: o.item.poster ? <ServedImage alt="" image={o.item.poster} sizes={THUMB_SIZES} /> : undefined,
  disk: o.disk,
  files: o.files,
  choices: o.choices,
});

// The best guess is the first, when its name agrees; the rest are the others to pick from.
const needOf = (n: LibraryNeedDTO): LibraryNeed => {
  const candidates = n.candidates.map(candidateOf);
  const best = candidates[0]?.nameMatches ? candidates[0] : undefined;
  return {
    id: n.item.id,
    kind: n.item.kind,
    folder: n.folder,
    files: n.files.map((f) => f.path),
    lengthMillis: n.files[0]?.lengthMillis ?? 0,
    bytes: n.files[0]?.size ?? 0,
    // The file name heads the card, so the frame is decorative.
    frame: n.frame ? <ServedImage alt="" image={n.frame} sizes={FRAME_SIZES} /> : undefined,
    best,
    others: best ? candidates.slice(1) : candidates,
  };
};

// A search for a title by name, for "Pick a different title" and "Wrong title?".
const searchLibraryTitles: LibraryNeedSearch = async (query, kind) => {
  const body = unwrap(await libraryApi.searchLibraryTitles({ q: query, kind }));
  if (!body) throw new Error("Couldn't search");
  return body.results.map((r) => ({
    externalId: r.externalId,
    kind: r.kind,
    name: r.name,
    year: r.year,
    overview: r.overview,
    nameMatches: false,
    yearMatches: false,
    lengthMatches: false,
    episodesMatches: false,
  }));
};

// Asks for the list only while `enabled`. Needs you's own screen draws its cards from it, and an
// admin's wall reads it to mark the unidentified titles while any are waiting; the count itself
// comes from the status.
const useLibraryNeeds = (enabled = true) => {
  const queryClient = useQueryClient();
  const list = libraryApi.useListLibraryNeeds({ query: { enabled } });
  const needs = useMemo(() => (unwrap(list.data)?.needs ?? []).map(needOf), [list.data]);
  const orders = useMemo(() => (unwrap(list.data)?.orders ?? []).map(orderNeedOf), [list.data]);
  const problems = useMemo(() => (unwrap(list.data)?.problems ?? []).map(problemOf), [list.data]);

  const refresh = useCallback(
    () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: libraryApi.getListLibraryNeedsQueryKey() }),
        queryClient.invalidateQueries({ queryKey: libraryApi.getLibraryStatusQueryKey() }),
        queryClient.invalidateQueries({ queryKey: libraryApi.getListLibraryItemsQueryKey() }),
      ]),
    [queryClient],
  );
  const link = libraryApi.useLinkLibraryItem({ mutation: { onSettled: refresh } });
  const ignore = libraryApi.useIgnoreLibraryItem({ mutation: { onSettled: refresh } });
  const order = libraryApi.useChooseLibraryEpisodeOrder({ mutation: { onSettled: refresh } });
  const keep = libraryApi.useKeepLibraryItem({ mutation: { onSettled: refresh } });

  // A mutation that answers with an error status rejects, so the card puts the question back and
  // says it wasn't saved.
  const answers: LibraryNeedsAnswers = {
    onLink: async (id, externalId) => {
      await link.mutateAsync({ id, data: { externalId } });
    },
    onIgnore: async (id) => {
      await ignore.mutateAsync({ id });
    },
    onChooseOrder: async (id, answer) => {
      await order.mutateAsync({ id, data: answer });
    },
  };

  const onKeep = async (id: string) => {
    await keep.mutateAsync({ id });
  };

  return {
    onKeep,
    needs,
    orders,
    problems,
    loaded: list.data !== undefined,
    error: list.error,
    refetch: list.refetch,
    answers,
    onSearch: searchLibraryTitles,
  };
};

export { searchLibraryTitles, useLibraryNeeds };
