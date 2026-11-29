import type { CycleSlotDTO } from "@loomarr/api/models/cycleSlotDTO";
import { Badge, Icon, icons, Stack, Text } from "@loomarr/design-system";
import type { SlotRowProps } from "./slot-row.type";

// seasonEpisode — "S1E5" from a slot's season/episode (both > 0), else "". A movie or an
// unnumbered item carries 0s and gets no marker.
const seasonEpisode = (slot: CycleSlotDTO): string =>
  slot.season && slot.episode ? `S${slot.season}E${slot.episode}` : "";

// One cycle slot: a program (show · SxxExx — episode), a pending acquisition (muted "coming
// soon"), or a break (a thin divider — Tunarr owns the clip, this is just the gap). `showTitle`
// is the show name resolved from the slot's key by the caller's lineup map (a series episode
// otherwise reads as a bare episode title with no show context on a multi-show channel).
const SlotRow = ({ slot, index, showTitle }: SlotRowProps) => {
  if (slot.kind === "break") {
    return (
      <Stack
        align="center"
        aria-label="Commercial break"
        direction="row"
        gap="inline"
        paddingVertical={6}
        render="li"
      >
        <Stack backgroundColor="borderDecorative" flexBasis="0%" flexGrow={1} height={1} />
        <Text as="span" textRole="hint" tone="secondary">
          Commercial break
        </Text>
        <Stack backgroundColor="borderDecorative" flexBasis="0%" flexGrow={1} height={1} />
      </Stack>
    );
  }
  const pending = slot.kind === "pending";
  const se = seasonEpisode(slot);
  const episodeTitle = slot.title || "Untitled";
  // Show the show-name prefix only when it adds information — a series episode ("Bluey" +
  // "Grandad"), not a movie whose lineup name equals its own title ("Shrek" + "Shrek").
  const showPrefix = showTitle && showTitle !== episodeTitle ? showTitle : "";
  return (
    <Stack
      align="center"
      backgroundColor={pending ? "transparent" : "$surfaceRaised"}
      borderColor="borderDecorative"
      borderRadius={6}
      borderStyle={pending ? "dashed" : "solid"}
      borderWidth={1}
      direction="row"
      gap="control"
      paddingHorizontal={12}
      paddingVertical={8}
      render="li"
    >
      <Text as="span" style={{ flexShrink: 0, width: 24 }} textAlign="right" textRole="mono">
        {index + 1}
      </Text>
      {pending ? (
        <Icon decorative glyph={icons.time} size="compact" tone="muted" />
      ) : (
        <Icon decorative glyph={icons.channels} size="compact" tone="muted" />
      )}
      <Stack
        align="baseline"
        direction="row"
        flexBasis="0%"
        flexGrow={1}
        flexShrink={1}
        gap="1.5"
        minWidth={0}
        render="span"
      >
        {showPrefix ? (
          <Text as="span" style={{ flexShrink: 0 }} textRole="cardLabel" tone="primary">
            {showPrefix}
          </Text>
        ) : null}
        {se ? (
          <Text as="span" style={{ flexShrink: 0 }} textRole="mono">
            {se}
          </Text>
        ) : null}
        {/* The em dash separates the show/SxxExx from the episode title, only when there's a
            show prefix to separate from — a movie (title == its own name) just shows its title. */}
        {showPrefix ? (
          <Text as="span" style={{ flexShrink: 0 }} textRole="compact" tone="secondary">
            —
          </Text>
        ) : null}
        <Text
          as="span"
          numberOfLines={1}
          style={pending ? { fontStyle: "italic" } : undefined}
          textRole="compact"
          tone={pending ? "secondary" : "primary"}
        >
          {episodeTitle}
        </Text>
        {pending ? (
          <Text as="span" style={{ flexShrink: 0, fontStyle: "italic" }} textRole="compact" tone="secondary">
            (coming soon)
          </Text>
        ) : null}
      </Stack>
      {slot.part && slot.part > 0 ? (
        <Badge shape="square" tone="neutral">
          Part {slot.part}
        </Badge>
      ) : null}
    </Stack>
  );
};

export { SlotRow };
