import { LetterRail, Skeleton, useWindowWidth } from "@loomarr/design-system";
import { type ReactNode, useCallback, useMemo, useState } from "react";
import { View } from "react-native";

import { LibraryGrid } from "../../library-grid";
import { Line, PAGE_GUTTER, Stack } from "../../library-poster";
import type { LibraryShelfLetter, LibraryShelfProps, LibraryShelfTitle } from "../library-shelf.type";
import { Tile } from "../title-tile";

// The grid is 6 across on a desktop, 4 on a tablet and 3 on a phone, by the window as in the mock.
// The wall's desktop layout starts here: six posters across, with the letter rail beside them.
const DESKTOP = 1024;
const columnsFor = (width: number) => (width >= DESKTOP ? 6 : width >= 768 ? 4 : 3);

// A row's first guess before it is measured: a poster's 2:3 box (the content width less the
// control gaps, per column) over the inline gap, the caption's 56 px floor and the section gap.
const estimateRowHeight = (width: number, columns: number, rail: number) => {
  const gutter = width >= 768 ? PAGE_GUTTER.wide : PAGE_GUTTER.phone;
  const content = Math.min(1152, width - 2 * gutter) - rail;
  const poster = (content - (columns - 1) * 12) / columns;
  return Math.round(poster * 1.5 + 8 + 56 + 24);
};

// One row of cells, each filled out with empty cells so the last row's posters keep their width.
const Row = ({ columns, children }: { columns: number; children: ReactNode[] }) => (
  // A row is layout only; the titles are the list's items.
  <Line alignItems="flex-start" flexWrap="nowrap" gap="control" paddingBottom="section" role="none">
    {children}
    {Array.from({ length: columns - children.length }, (_, i) => `slot-${i}`).map((slot) => (
      <Stack aria-hidden flexBasis={0} flexGrow={1} flexShrink={1} key={slot} />
    ))}
  </Line>
);

// The rail's own width and the gap before it.
const RAIL_SPACE = 40;

// The letter the reader is at: the one just jumped to while its title is in the top row, else
// the last letter that starts at or before the top row's first title.
const letterAt = (
  letters: readonly LibraryShelfLetter[],
  first: number,
  columns: number,
  jump: LibraryShelfProps["jump"],
) => {
  if (jump && jump.index >= first && jump.index < first + columns) return jump.letter;
  let at = letters[0];
  for (const entry of letters) if (entry.offset <= first) at = entry;
  return at?.letter;
};

// The grid as rows, with the letter rail beside it on a desktop window. LibraryGrid mounts only the
// rows near the screen. The rail stays put while the wall scrolls past it.
const TitleGrid = ({
  titles,
  onOpenTitle,
  titleLink,
  onEndReached,
  letters,
  onJump,
  jump,
  jumpingTo,
}: Pick<
  LibraryShelfProps,
  "titles" | "onOpenTitle" | "titleLink" | "onEndReached" | "letters" | "onJump" | "jump" | "jumpingTo"
>) => {
  const width = useWindowWidth();
  const columns = columnsFor(width);
  const [topRow, setTopRow] = useState(0);
  const onTopRowChange = useCallback((row: number) => setTopRow(row), []);
  const rail = width >= DESKTOP && letters && letters.length > 0 && onJump ? letters : undefined;
  // The rows and how one is drawn keep their identity while the wall scrolls, so LibraryGrid
  // redraws no poster for a new top row.
  const rows = useMemo(() => {
    const split: LibraryShelfTitle[][] = [];
    for (let i = 0; i < titles.length; i += columns) split.push(titles.slice(i, i + columns));
    return split;
  }, [titles, columns]);
  const renderRow = useCallback(
    (row: LibraryShelfTitle[]) => (
      <Row columns={columns}>
        {row.map((title) => (
          <Stack flexBasis={0} flexGrow={1} flexShrink={1} key={title.id} minWidth={0} role="listitem">
            <Tile link={titleLink?.(title.id)} onOpen={() => onOpenTitle(title.id)} title={title} />
          </Stack>
        ))}
      </Row>
    ),
    [columns, titleLink, onOpenTitle],
  );
  const grid = (
    <LibraryGrid
      estimateRowHeight={estimateRowHeight(width, columns, rail ? RAIL_SPACE : 0)}
      label="Titles"
      onEndReached={onEndReached}
      onTopRowChange={onTopRowChange}
      renderRow={renderRow}
      rowKey={(row, index) => row[0]?.id ?? `row-${index}`}
      rows={rows}
      scrollTo={jump ? { row: Math.floor(jump.index / columns), request: jump.request } : undefined}
    />
  );
  // The grid keeps its place in the tree with and without the rail, so it is never remounted.
  return (
    // The rail is first in the document, so Tab reaches it before the endless grid; the reversed
    // row draws it on the right.
    <Line alignItems="flex-start" flexDirection="row-reverse" flexWrap="nowrap" gap="control" role="none">
      {rail ? (
        <View style={{ alignSelf: "flex-start", position: "sticky", top: 8 } as object}>
          <LetterRail
            available={rail.map((entry) => entry.letter)}
            busy={jumpingTo}
            current={letterAt(rail, topRow * columns, columns, jump)}
            onSelect={(letter) => {
              const entry = rail.find((candidate) => candidate.letter === letter);
              if (entry) onJump?.(entry);
            }}
          />
        </View>
      ) : null}
      <Stack flexBasis={0} flexGrow={1} flexShrink={1} minWidth={0}>
        {grid}
      </Stack>
    </Line>
  );
};

// The first page on its way: two rows of poster-shaped placeholders with their captions' lines.
const LOADING_ROWS = 2;
const Loading = () => {
  const columns = columnsFor(useWindowWidth());
  const cells = Array.from({ length: columns }, (_, i) => `cell-${i}`);
  return (
    <Stack aria-busy aria-label="Loading your titles" role="status">
      {Array.from({ length: LOADING_ROWS }, (_, r) => `row-${r}`).map((row) => (
        <Row columns={columns} key={row}>
          {cells.map((cell) => (
            <Stack flexBasis={0} flexGrow={1} flexShrink={1} gap="inline" key={cell} minWidth={0}>
              <Stack aspectRatio={2 / 3} width="100%">
                <Skeleton height="100%" shape="media" width="100%" />
              </Stack>
              <Skeleton width="80%" />
              <Skeleton width="50%" />
            </Stack>
          ))}
        </Row>
      ))}
    </Stack>
  );
};

export { Loading, TitleGrid };
