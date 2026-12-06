import { Action, Text, useWindowWidth } from "@loomarr/design-system";

import { StatePanel } from "../../../state-panel";
import { Line, Stack } from "../../library-poster";
import type { LibraryShelfProps } from "../library-shelf.type";
import { titlesWord } from "../shelf-count";

// No folder chosen yet: the shelf is dead air until Loomarr knows where the media is.
const DeadAir = ({ onOpenSettings }: { onOpenSettings: () => void }) => (
  <StatePanel
    action={{ label: "Tell Loomarr where your media is", onPress: onOpenSettings }}
    description="Point it at your movie and show folders and your shelf fills up on its own."
    kind="empty"
    title="Dead air"
  />
);

// A member's wall with no titles at all: there is nothing for them to set up, so no action.
const EmptyLibrary = () => (
  <StatePanel
    description="Movies and shows appear here once they're added."
    kind="empty"
    title="Nothing in the Library yet"
  />
);

// Movies or Shows with nothing in it: the empty panel, worded for the tab, back to everything.
const EmptyTab = ({ kind, onShowEverything }: { kind: "movie" | "series"; onShowEverything: () => void }) => {
  const what = kind === "movie" ? "movie" : "show";
  return (
    <StatePanel
      action={{ label: "Show everything", onPress: onShowEverything }}
      description={`When a ${what} lands in one of your folders, it shows up here.`}
      kind="empty"
      title={`No ${what}s yet`}
    />
  );
};

// A genre with nothing in the tab (the genre is kept as the tab changes): back to every genre.
const EmptyGenre = ({
  genre,
  kind,
  onAllGenres,
}: {
  genre: string;
  kind: LibraryShelfProps["filter"];
  onAllGenres: () => void;
}) => {
  const what = kind === "movie" ? "movies" : kind === "series" ? "shows" : "titles";
  return (
    <StatePanel
      action={{ label: "Show every genre", onPress: onAllGenres }}
      description="Pick another genre, or show them all."
      kind="empty"
      title={`No ${what} in ${genre}`}
    />
  );
};

// Filters on and nothing left: the one way back is clearing them.
const EmptyFilters = ({ onClear }: { onClear: () => void }) => (
  <StatePanel
    action={{ label: "Clear filters", onPress: onClear }}
    description="Remove a filter, or clear them all."
    kind="empty"
    title="No titles match these filters"
  />
);

// A search that found nothing: what was asked, what the search reads, and the way back. With a
// genre or another filter on, the search is inside it, so leaving it is a way back too.
const NoMatch = ({
  search,
  total,
  onClear,
  onAllGenres,
  onClearFilters,
}: {
  search: string;
  total?: number;
  onClear: () => void;
  onAllGenres?: () => void;
  onClearFilters?: () => void;
}) => {
  const wide = useWindowWidth() >= 768;
  return (
    <Stack
      alignItems={wide ? "center" : "flex-start"}
      gap="control"
      paddingVertical={wide ? 64 : "section"}
      role="status"
    >
      <Text as="h2" textAlign={wide ? "center" : "left"} textRole="headline">
        {`Nothing here matches “${search}”`}
      </Text>
      <Text textAlign={wide ? "center" : "left"} textRole="body" tone="secondary">
        {onClearFilters
          ? "Search looks at titles, years and genres, only in titles that match your filters."
          : total === undefined
            ? "Search looks at titles, years and genres."
            : `Search looks at titles, years and genres across all ${titlesWord(total)}.`}
      </Text>
      <Line>
        <Action density={wide ? "pointer" : "touch"} onPress={onClear} variant="outline">
          Clear search
        </Action>
        {onAllGenres ? (
          <Action density={wide ? "pointer" : "touch"} onPress={onAllGenres} variant="outline">
            Show every genre
          </Action>
        ) : null}
        {onClearFilters ? (
          <Action density={wide ? "pointer" : "touch"} onPress={onClearFilters} variant="outline">
            Clear filters
          </Action>
        ) : null}
      </Line>
    </Stack>
  );
};

export { DeadAir, EmptyFilters, EmptyGenre, EmptyLibrary, EmptyTab, NoMatch };
