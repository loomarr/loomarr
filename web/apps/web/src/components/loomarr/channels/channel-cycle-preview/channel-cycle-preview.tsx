import { Badge, Stack, Text } from "@loomarr/design-system";
import { useState } from "react";
import { useHouseholdTimeZone } from "@/channels/use-household-time-zone";
import { EmptyState, ErrorState } from "../../feedback";
import { ActiveRuleBar } from "./active-rule-bar";
import type { ChannelCyclePreviewProps } from "./channel-cycle-preview.type";
import { ExcludedPanel } from "./excluded-panel";
import { PreviewTimePicker } from "./preview-time-picker";
import { SlotRow } from "./slot-row";
import { TracePanel } from "./trace-panel";
import { useCyclePreview } from "./use-cycle-preview";

// ChannelCyclePreview — the time-travel preview (programming-design §8.1): a pure,
// read-only look at what would air at a chosen wall-clock, computed by the IDENTICAL
// ComputeDesiredAt the reconciler runs. Its whole point is making first-match-by-
// priority legible — "at Saturday 9am, the Weekend TNG marathon rule is active" — so the
// active-rule attribution is the most prominent thing on the panel, not a footnote.
const ChannelCyclePreview = ({ channelId, lineupKeys, draftPolicy }: ChannelCyclePreviewProps) => {
  const [at, setAt] = useState("");
  const timeZone = useHouseholdTimeZone();
  const { body, isLoading, error, retry } = useCyclePreview(channelId, at, draftPolicy);

  // key → show title, from the channel's lineup, so each episode slot names its show.
  const showByKey = new Map((lineupKeys ?? []).map((e) => [e.key, e.title]));

  return (
    <Stack gap="control" render="section">
      <div>
        <Stack align="center" direction="row" gap="inline">
          <Text as="h3" textRole="heading">
            Preview what airs
          </Text>
          {/* ⚠ Says WHICH schedule is on screen. Without it, a draft preview and a saved one
              are indistinguishable — and an author who has just edited a rule would have no
              way to tell whether they are looking at their change or at what is live. */}
          {draftPolicy ? (
            <Badge shape="square" tone="neutral">
              Unsaved changes
            </Badge>
          ) : null}
        </Stack>
        <Text as="p" textRole="compact" tone="secondary">
          {draftPolicy
            ? "What would air if you applied these changes. Time-travel to any moment to check a rule before saving."
            : "Time-travel the schedule. See exactly which rule wins and what plays at any moment, past or future."}
        </Text>
      </div>

      <PreviewTimePicker at={at} timeZone={timeZone} onValueChange={setAt} />

      {isLoading ? (
        <Text as="p" textRole="compact" tone="secondary">
          Loading preview…
        </Text>
      ) : error || !body ? (
        <ErrorState error={error} onRetry={retry} />
      ) : (
        <Stack gap="control">
          <ActiveRuleBar activeRule={body.activeRule} windowMs={body.windowMs} />

          {!body.slots || body.slots.length === 0 ? (
            <EmptyState title="Nothing scheduled" description="No slots resolved for this moment yet." />
          ) : (
            // A long cycle (a whole-run marathon resolves to 50 slots) would run off the
            // page; cap the list to a comfortable window and let it scroll INSIDE. max-height
            // means a short cycle isn't boxed — the scroll only appears once it's actually long.
            // data-scroll="thin" (styles.css) is the token-keyed slim scrollbar (thin thumb, no
            // reserved gutter — short lists render unshifted; see the rule's note).
            // tabIndex + aria-label make the scroll region keyboard-reachable (WCAG 2.1.1,
            // scrollable-region-focusable): rows are non-focusable text, so without a Tab stop
            // on the region itself a keyboard user couldn't scroll past the fold. NOTE: no
            // role override — the <ul> keeps its implicit role="list" (a role="group" would
            // orphan the <li> children and trip the `listitem` rule); aria-label names the
            // list without changing that role.
            <Stack
              data-scroll="thin"
              gap="1.5"
              maxHeight={384}
              overflowY="auto"
              render="ul"
              tabIndex={0}
              aria-label="Scheduled slots"
            >
              {body.slots.map((slot, i) => (
                <SlotRow
                  // The index is only a disambiguator here (multiple breaks, or the same key
                  // airing twice in a marathon share a `kind`+`key`) — position is otherwise
                  // stable within a single preview response, which never reorders in place.
                  // biome-ignore lint/suspicious/noArrayIndexKey: disambiguator, not the sole key
                  key={`${slot.kind}-${slot.key ?? ""}-${i}`}
                  slot={slot}
                  index={i}
                  showTitle={slot.key ? showByKey.get(slot.key) : undefined}
                />
              ))}
            </Stack>
          )}

          {/* ⚠ BELOW the schedule, deliberately. The question it answers ("why isn't X on?")
              is one you ask after looking at what IS on and finding something missing — put
              first, it would read as an error banner on a channel that is working correctly. */}
          <ExcludedPanel excluded={body.excluded} />
          <TracePanel trace={body.trace} />
        </Stack>
      )}
    </Stack>
  );
};

export { ChannelCyclePreview };
