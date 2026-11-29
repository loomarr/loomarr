import { ExcludedItemDTOReason } from "@loomarr/api/models/excludedItemDTOReason";
import { Disclosure, Stack, Text } from "@loomarr/design-system";
import { useState } from "react";
import type { ExcludedPanelProps } from "./excluded-panel.type";

// REASON_LABEL — why the scheduler refused an item, in the operator's words.
//
// ⚠ Keyed off the generated `ExcludedItemDTOReason` symbol, not hand-typed strings: `reason` is
// a closed BE enum, so a value added server-side must fail the typecheck here rather than
// silently render as a blank label.
const REASON_LABEL: Record<ExcludedItemDTOReason, string> = {
  [ExcludedItemDTOReason.over_ceiling]: "Rated above this channel's audience ceiling",
  [ExcludedItemDTOReason.unrated]: "No usable rating, and this channel excludes unrated content",
  [ExcludedItemDTOReason.out_of_scope]: "Outside the channel's era, genres, or runtime limits",
  [ExcludedItemDTOReason.out_of_season]: "Benched — outside its seasonal window right now",
};

// A refusal by the AUDIENCE ceiling is styled apart from one by a taste filter. They are not the
// same event: an out-of-scope drop is a curation choice the operator made, while an over-ceiling
// or unrated drop is a safety gate firing, and the operator's likely next action differs
// (loosen the era vs. go fix the rating on the item, or accept it).
const isSafetyReason = (reason: ExcludedItemDTOReason): boolean =>
  reason === ExcludedItemDTOReason.over_ceiling || reason === ExcludedItemDTOReason.unrated;

// ExcludedPanel — "why isn't X on my channel", answered (#263).
//
// ⚠ Every reconcile computes this report: the scheduler knows which titles it refused and why.
// This panel is the only place anyone sees it; without it, diagnosing one over-ceiling episode
// means querying the media server by hand.
//
// Collapsed by default: on a healthy channel it is a footnote, and a channel with a tight era
// filter can legitimately refuse dozens of titles — an expanded list would bury the schedule
// this panel exists to show. The COUNTS stay visible in the trigger row so nothing is hidden,
// only folded.
const ExcludedPanel = ({ excluded }: ExcludedPanelProps) => {
  const [expanded, setExpanded] = useState(false);
  const items = excluded.items ?? [];
  // Nothing refused ⇒ render nothing at all. An "Excluded (0)" row is noise on the overwhelming
  // majority of channels, and its absence is not ambiguous: the schedule above IS the answer.
  if (items.length === 0) return null;

  const safety = excluded.overCeiling + excluded.unrated;
  return (
    <Disclosure
      label={`${items.length} ${items.length === 1 ? "title" : "titles"} not airing`}
      description={
        safety > 0 ? `${safety} held back by the audience ceiling` : "Filtered out by this channel's rules"
      }
      expanded={expanded}
      onExpandedChange={setExpanded}
    >
      {/* Same scroll treatment as the slot list: a tight era filter can refuse dozens,
            and the panel must not run off the page. tabIndex + aria-label keep the region
            keyboard-reachable (WCAG 2.1.1) — the rows are non-focusable text. */}
      <Stack
        data-scroll="thin"
        divided
        maxHeight={256}
        overflowY="auto"
        render="ul"
        tabIndex={0}
        aria-label="Titles not airing"
      >
        {items.map((item, i) => (
          <Stack
            // ⚠ The key is NOT `item.key` alone: a per-episode ceiling refusal carries its
            // SERIES key, so several rows legitimately share one. Title disambiguates them
            // (it holds the SxxEyy), and the index closes the remaining gap.
            // biome-ignore lint/suspicious/noArrayIndexKey: disambiguator, not the sole key
            key={`${item.key}-${item.title}-${i}`}
            paddingHorizontal={12}
            paddingVertical={8}
            gap="0.5"
            render="li"
          >
            <Text as="span" numberOfLines={1} textRole="compact" tone="primary">
              {item.title || item.key}
            </Text>
            <Text as="span" textRole="hint" tone={isSafetyReason(item.reason) ? "warning" : "secondary"}>
              {REASON_LABEL[item.reason]}
            </Text>
          </Stack>
        ))}
      </Stack>
    </Disclosure>
  );
};

export { ExcludedPanel };
