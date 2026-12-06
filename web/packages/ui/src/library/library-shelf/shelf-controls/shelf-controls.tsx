import {
  Action,
  BottomSheet,
  CompactSelect,
  Dialog,
  DialogClose,
  DialogContent,
  DialogTrigger,
  Field,
  Tabs,
  Text,
  useWindowWidth,
  VisuallyHidden,
} from "@loomarr/design-system";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { ScrollView, useWindowDimensions } from "react-native";

import { FilterPanel, type FocusTarget, filterCount } from "../../library-filters";
import { Line, Stack } from "../../library-poster";
import {
  ALL_GENRES,
  EVERY_GENRE,
  genreOptions,
  ORDER_OPTIONS,
  PHRASE_DENSITY,
  PhraseMenu,
  Sentence,
} from "../../library-sentence";
import type { LibraryShelfProps } from "../library-shelf.type";
import { titlesWord } from "../shelf-count";

const FILTERS: { label: string; value: LibraryShelfProps["filter"] }[] = [
  { label: "All", value: "all" },
  { label: "Movies", value: "movie" },
  { label: "Shows", value: "series" },
  { label: "Collections", value: "collections" },
];

// The server matches a genre in any case; the list's own spelling is the one shown.
const listedGenre = (genres: LibraryShelfProps["genres"], genre: string | undefined) =>
  genres?.find((g) => g.name.toLowerCase() === genre?.toLowerCase());

// Storybook's docgen resolves each call in an exported component's body to its import, and parsing
// react-native's Flow source fails the build. Calling the react-native hook here keeps it out of
// Controls' body.
const useWindowHeight = () => useWindowDimensions().height;

// A choice in the phone's sheet under the words that name it, as the other filters draw theirs.
const Labelled = ({ label, children }: { label: string; children: ReactNode }) => (
  <Stack gap="inline">
    <Text textRole="compact" tone="secondary">
      {label}
    </Text>
    {children}
  </Stack>
);

// The tabs, then the search, the order and the genre. From a tablet up the tabs are section-size
// words with the search at the end of their line, and under them one sentence says how many titles
// show, in what order and what narrows them, each phrase the control that changes it. On a phone one line holds the search and Filters with the tabs under it,
// so Movies or Shows is one tap away, and Filters opens a sheet with the order, the genre and the
// rest, so the posters start near the top.
const Controls = ({
  filter,
  onFilterChange,
  counts,
  sort,
  onSortChange,
  genres,
  genre,
  onGenreChange,
  search,
  onSearchChange,
  showSearch,
  focusTabs,
  filtering,
  moreRef,
}: Pick<
  LibraryShelfProps,
  | "filter"
  | "onFilterChange"
  | "counts"
  | "sort"
  | "onSortChange"
  | "genres"
  | "genre"
  | "onGenreChange"
  | "search"
  | "onSearchChange"
  | "filtering"
  | "focusTabs"
> & { showSearch: boolean; moreRef: (node: unknown) => void }) => {
  const wide = useWindowWidth() >= 768;
  const [open, setOpen] = useState(false);
  const [sheetOpen, setSheetOpen] = useState(false);
  const searchNode = useRef<FocusTarget | null>(null);
  const moreNode = useRef<FocusTarget | null>(null);
  const height = useWindowHeight();
  // The sheet is the phone's alone. A window that grows past it takes the sheet and Filters away,
  // so the sheet closes and focus goes to More filters, or the search field without it.
  useEffect(() => {
    if (!wide || !sheetOpen) return;
    setSheetOpen(false);
    (moreNode.current ?? searchNode.current)?.focus();
  }, [wide, sheetOpen]);
  // On a phone the controls are tapped, so they take the design system's touch targets.
  const density = wide ? "pointer" : "touch";
  const tabs = (
    <Tabs
      appearance="underline"
      density={density}
      focusOnMount={focusTabs}
      label="What to show"
      onValueChange={onFilterChange}
      options={FILTERS}
      size={wide ? "section" : undefined}
      value={filter}
    />
  );
  const searchField = (
    <Field
      accessibilityLabel="Search titles"
      density={density}
      onChangeText={onSearchChange}
      placeholder="Search titles, years, genres"
      ref={(node) => {
        searchNode.current = node as FocusTarget | null;
      }}
      value={search}
    />
  );
  const order = (
    <CompactSelect
      density={density}
      label="Order"
      onValueChange={onSortChange}
      options={ORDER_OPTIONS}
      value={sort}
    />
  );
  const listed = listedGenre(genres, genre);
  const chosen = listed?.name ?? genre;
  const genreSelect = (
    <CompactSelect
      density={density}
      label="Genre"
      onValueChange={(next) => onGenreChange(next === ALL_GENRES ? undefined : next)}
      options={genreOptions(genres ?? [], chosen)}
      value={chosen ?? ALL_GENRES}
    />
  );
  const on = filtering ? filterCount(filtering) : 0;
  // How many titles the choices leave, for the desktop sentence and the phone sheet's way out: with
  // filters or a search on, the list's own total (the tab counts ignore the search); with a genre
  // chosen, that genre's; else the tab's. A search with no list total says nothing, so the sentence
  // drops the count and the sheet's button reads Done.
  const searching = search.trim() !== "";
  const filtered = on > 0 || searching || Boolean(filtering && genre);
  const shown = filtered
    ? filtering?.total
    : genre
      ? listed?.titles
      : counts && filter !== "collections"
        ? counts[filter]
        : undefined;
  if (wide) {
    return (
      <Stack gap="inline">
        <Line alignItems="stretch" columnGap={0} flexWrap="nowrap">
          {/* The tabs sit at the foot of the row, so their rule meets the search's on one line. */}
          <Stack flex={1} justifyContent="flex-end" minWidth={0}>
            {tabs}
          </Stack>
          {/* The tabs' rule carries on under the search, so the two read as one line. */}
          {showSearch ? (
            <Stack
              borderBottomColor="borderDecorative"
              borderBottomWidth={1}
              flexShrink={1}
              justifyContent="flex-end"
              minWidth={0}
              paddingBottom="inline"
              paddingLeft="control"
              width={288}
            >
              {searchField}
            </Stack>
          ) : null}
        </Line>
        {/* Collections keeps this wrapper without the search and the sentence: the tabs hold one
            place in the tree, so they are not remounted and keep focus. */}
        {showSearch ? (
          <Sentence>
            {shown === undefined ? null : (
              <Text textRole="compact" tone="secondary">
                {titlesWord(shown)}
              </Text>
            )}
            <PhraseMenu
              label="order"
              onValueChange={onSortChange}
              options={ORDER_OPTIONS}
              value={sort}
              words={ORDER_OPTIONS.find((o) => o.value === sort)?.label ?? ""}
            />
            <PhraseMenu
              label="genre"
              onValueChange={(next) => onGenreChange(next === ALL_GENRES ? undefined : next)}
              options={genreOptions(genres ?? [], chosen)}
              value={chosen ?? ALL_GENRES}
              words={chosen ?? EVERY_GENRE}
            />
            {filtering ? (
              <Action
                aria-expanded={open}
                density={PHRASE_DENSITY}
                icon={open ? "channelUp" : "channelDown"}
                iconPlacement="end"
                onPress={() => setOpen(!open)}
                ref={(node) => {
                  moreNode.current = node as FocusTarget | null;
                  moreRef(node);
                }}
                variant="ghost"
              >
                {on > 0 ? `More filters (${on})` : "More filters"}
              </Action>
            ) : null}
          </Sentence>
        ) : null}
        {showSearch && filtering && open ? <FilterPanel filtering={filtering} /> : null}
      </Stack>
    );
  }
  // What the sheet holds that narrows the wall. The order narrows nothing, and Movies or Shows is
  // chosen on the page, not in the sheet.
  const narrowing = on + (genre ? 1 : 0);
  // Collections has nothing to search or filter, so its line is the tabs alone. The tabs keep their
  // place as the search line comes and goes, so focus stays on the tab that was pressed.
  return (
    <Stack gap="control">
      {showSearch ? (
        <Line flexWrap="nowrap" gap="control">
          <Stack flex={1} minWidth={0}>
            {searchField}
          </Stack>
          <Dialog onOpenChange={setSheetOpen} open={sheetOpen}>
            <DialogTrigger>
              <Action density="touch" icon="filter" ref={moreRef} variant="outline">
                {narrowing > 0 ? `Filters (${narrowing})` : "Filters"}
              </Action>
            </DialogTrigger>
            <DialogContent accessibilityLabel="Filters" placement="bottom">
              <BottomSheet handle={false}>
                {/* A short window scrolls the choices; the way out stays in reach under them. */}
                <ScrollView style={{ maxHeight: height * 0.7 }}>
                  <Stack gap="control">
                    <Text as="h2" density="touch" textRole="label">
                      Filters
                    </Text>
                    <Labelled label="Order">{order}</Labelled>
                    <Labelled label="Genre">{genreSelect}</Labelled>
                    {filtering ? <FilterPanel filtering={filtering} /> : null}
                  </Stack>
                </ScrollView>
                {/* A changing button name is not announced, and the page's live region is hidden
                    while the sheet is open. */}
                <VisuallyHidden>
                  <Stack role="status">
                    {shown === undefined ? null : <Text textRole="compact">{titlesWord(shown)}</Text>}
                  </Stack>
                </VisuallyHidden>
                <DialogClose>
                  <Action density="touch" tone="primary">
                    {shown === undefined ? "Done" : `Show ${titlesWord(shown)}`}
                  </Action>
                </DialogClose>
              </BottomSheet>
            </DialogContent>
          </Dialog>
        </Line>
      ) : null}
      {tabs}
    </Stack>
  );
};

export { Controls, listedGenre };
