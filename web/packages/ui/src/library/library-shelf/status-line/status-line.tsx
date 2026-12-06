import { Action, ProgressTrack, StatusDot, Text, useWindowWidth } from "@loomarr/design-system";
import type { ComponentProps } from "react";

import { Line, Stack, Twirl } from "../../library-poster";
import { detailsWaiting, folderName, heldTitle, scanHeadline } from "../../library-words";
import type { LibraryShelfAdmin } from "../library-shelf.type";
import { count } from "../shelf-count";

// "6 need you · Review": the count and the way to Needs you's own page, which has no Review.
const NeedsYouLine = ({ needsYou, onOpenNeeds }: { needsYou: number; onOpenNeeds?: () => void }) => {
  const wide = useWindowWidth() >= 768;
  return (
    <Line flexWrap="nowrap">
      <StatusDot label="Needs you" tone="warn" />
      <Text textRole="label">{needsYou === 1 ? "1 needs you" : `${count(needsYou)} need you`}</Text>
      {/* One look at every width; on a phone it takes a touch target. */}
      {onOpenNeeds ? (
        <Action density={wide ? "pointer" : "touch"} onPress={onOpenNeeds} variant="ghost">
          Review
        </Action>
      ) : null}
    </Line>
  );
};

// The one line under the heading: what's going on, the one action it needs, and Needs you.
const StatusLine = ({
  admin: { status, checking, onCheckAgain, onRescan, onOpenNeeds },
  timeZone,
}: {
  admin: LibraryShelfAdmin;
  timeZone?: string;
}) => {
  // The wall says "Up to date" once nothing is being added; the long "All caught up" belongs to
  // Settings, where the whole import is told.
  const scan = scanHeadline(status.scan, true);
  const held = status.held[0];
  const offline = status.health === "folder_offline" ? status.offline[0] : undefined;
  const waiting = detailsWaiting(status.details, status.scan, timeZone);
  const density = useWindowWidth() >= 768 ? "pointer" : "touch";
  // What needs the maintainer comes first; the import's own words show only when nothing does.
  // Titles stuck waiting for details come after the folders: Settings says why.
  const alert: [ComponentProps<typeof StatusDot>["tone"], string] | undefined =
    status.health === "needs_folders"
      ? ["off", "Tell Loomarr where your media is"]
      : held
        ? ["warn", heldTitle(held)]
        : offline
          ? ["warn", `Can't reach your ${folderName(offline)} folder`]
          : waiting
            ? ["warn", waiting.line]
            : undefined;
  const importing = alert === undefined;
  const [tone, text] = alert ?? [scan.tone, scan.text];
  // An import still running for the other folders stays on the line after a held removal or an
  // offline folder: "Can't reach your Movies folder · Adding your media · Step 2 of 3 · 34%".
  const alongside =
    alert !== undefined && status.health !== "needs_folders" && scan.shortLine
      ? `${scan.text} · ${scan.shortLine}`
      : "";
  // An import that is adding titles draws its bar under its words: the preparation hue while it
  // runs, the neutral foreground while it waits for someone watching.
  const bar = importing && scan.running;
  return (
    <Line columnGap="section" paddingVertical="inline" rowGap="inline">
      <Stack gap={6}>
        <Line flexWrap="nowrap">
          {/* A step moving twirls; paused, done or off keeps the still dot. */}
          {importing && scan.moving ? <Twirl /> : <StatusDot label={text} tone={tone} />}
          <Text textRole="label">
            {/* "Adding your media · Step 1 of 3 · 21% · about 9 min left". */}
            {importing && scan.shortLine
              ? `${text} · ${scan.shortLine}`
              : alongside
                ? `${text} · ${alongside}`
                : text}
          </Text>
        </Line>
        {bar ? (
          <ProgressTrack
            maxWidth={240}
            percent={scan.percent}
            tone={status.scan.paused ? "elapsed" : "tune"}
            width="100%"
          />
        ) : null}
      </Stack>
      {status.needsYou > 0 ? <NeedsYouLine needsYou={status.needsYou} onOpenNeeds={onOpenNeeds} /> : null}
      {held ? (
        <Action density={density} onPress={onRescan} tone="primary">
          Check files again
        </Action>
      ) : offline ? (
        <Action density={density} disabled={checking} onPress={onCheckAgain} tone="primary">
          {checking ? "Checking…" : "Check again"}
        </Action>
      ) : null}
    </Line>
  );
};

export { StatusLine };
