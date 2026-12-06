import { Action, Text, useWindowWidth } from "@loomarr/design-system";
import { useRef } from "react";

import { ActiveFilters, type FocusTarget, filterCount } from "../library-filters";
import { Line, PAGE_GUTTER, Stack } from "../library-poster";
import { scanHeadline } from "../library-words";
import { DeadAir, EmptyFilters, EmptyGenre, EmptyLibrary, EmptyTab, NoMatch } from "./empty-states";
import type { LibraryShelfProps } from "./library-shelf.type";
import { Controls, listedGenre } from "./shelf-controls";
import { StatusLine } from "./status-line";
import { Loading, TitleGrid } from "./title-grid";

// THE WALL (#4476, design/library 2026-11-21): the posters first. An admin's one line about the
// library sits above them, with Needs you as a count and Review; then the tabs with their counts,
// the search and the order, and the 2:3 poster grid. A member gets the same wall with no line and
// no settings. Presentational: the app owns the requests and draws the artwork.
// Plain words per the mock's word sheet: "Getting ready", never a facts state.

const LibraryShelf = ({
  admin,
  filter,
  onFilterChange,
  focusTabs,
  counts,
  sort,
  onSortChange,
  genres,
  genre,
  onGenreChange,
  filtering,
  letters,
  onJump,
  jump,
  jumpingTo,
  search,
  onSearchChange,
  titles,
  loading,
  onOpenTitle,
  titleLink,
  onEndReached,
  collections,
  timeZone,
}: LibraryShelfProps) => {
  const fresh = admin?.status.health === "needs_folders";
  const onCollections = filter === "collections";
  const showTitles = !onCollections;
  const width = useWindowWidth();
  const wide = width >= 768;
  const searched = search.trim();
  const allGenres = () => onGenreChange(undefined);
  const chosenGenre = genre ? (listedGenre(genres, genre)?.name ?? genre) : undefined;
  // Filters past the genre are on, so an empty list is theirs and the way back clears them all.
  const filtered = filtering && filterCount(filtering) > 0 ? filtering : undefined;
  const empty = !loading && titles.length === 0;
  // Clearing takes away the control that was pressed; More filters (Filters on a phone) stays, so
  // focus goes there.
  const more = useRef<FocusTarget | null>(null);
  const focusMore = () => more.current?.focus();
  const clearFilters = filtered
    ? () => {
        focusMore();
        filtered.onClear();
      }
    : undefined;
  // The All tab with no titles. While an import is adding them, an admin's status line tells that
  // story, so the dead air panel waits until nothing is running.
  const emptyLibrary = !admin ? (
    <EmptyLibrary />
  ) : scanHeadline(admin.status.scan, true).running ? null : (
    <DeadAir onOpenSettings={admin.onOpenSettings} />
  );
  return (
    <Stack
      alignSelf="center"
      gap="section"
      maxWidth={1152 + 2 * PAGE_GUTTER.wide}
      padding={wide ? PAGE_GUTTER.wide : PAGE_GUTTER.phone}
      width="100%"
    >
      <Stack gap="inline">
        <Line flexWrap="nowrap" justifyContent="space-between">
          <Text as="h1" textRole="display">
            Library
          </Text>
          {admin ? (
            <Action
              density={wide ? "pointer" : "touch"}
              icon="settings"
              layout={wide ? "inline" : "icon"}
              onPress={admin.onOpenSettings}
              variant="ghost"
            >
              Library settings
            </Action>
          ) : null}
        </Line>
        {admin ? <StatusLine admin={admin} timeZone={timeZone} /> : null}
      </Stack>
      {fresh && admin ? (
        <DeadAir onOpenSettings={admin.onOpenSettings} />
      ) : (
        <>
          <Controls
            counts={counts}
            filter={filter}
            filtering={filtering}
            focusTabs={focusTabs}
            genre={genre}
            genres={genres}
            moreRef={(node) => {
              more.current = node as FocusTarget | null;
            }}
            onFilterChange={onFilterChange}
            onGenreChange={onGenreChange}
            onSearchChange={onSearchChange}
            onSortChange={onSortChange}
            search={search}
            showSearch={showTitles}
            sort={sort}
          />
          {showTitles && filtering ? (
            <ActiveFilters
              clearable={!empty}
              filtering={filtering}
              genre={chosenGenre}
              onGenreClear={allGenres}
              onLast={focusMore}
            />
          ) : null}
          {onCollections ? collections : null}
          {!showTitles ? null : loading ? (
            <Loading />
          ) : titles.length === 0 && searched !== "" ? (
            <NoMatch
              onAllGenres={chosenGenre && !filtered ? allGenres : undefined}
              onClear={() => onSearchChange("")}
              onClearFilters={clearFilters}
              search={searched}
              total={chosenGenre ? undefined : counts?.[filter]}
            />
          ) : titles.length === 0 && clearFilters ? (
            <EmptyFilters onClear={clearFilters} />
          ) : titles.length === 0 && chosenGenre ? (
            <EmptyGenre genre={chosenGenre} kind={filter} onAllGenres={allGenres} />
          ) : titles.length === 0 && (filter === "movie" || filter === "series") ? (
            <EmptyTab kind={filter} onShowEverything={() => onFilterChange("all")} />
          ) : titles.length === 0 && filter === "all" && searched === "" ? (
            emptyLibrary
          ) : (
            <TitleGrid
              jump={jump}
              jumpingTo={jumpingTo}
              letters={letters}
              onEndReached={onEndReached}
              onJump={onJump}
              onOpenTitle={onOpenTitle}
              titleLink={titleLink}
              titles={titles}
            />
          )}
        </>
      )}
    </Stack>
  );
};

export { LibraryShelf };
