import { ScheduleFactDTOReason } from "@loomarr/api/models/scheduleFactDTOReason";
import { Disclosure, Stack, Text } from "@loomarr/design-system";
import { useState } from "react";
import type { TracePanelProps } from "./trace-panel.type";

// Closed scheduler vocabulary rendered in operator language. This is intentionally keyed by
// the generated enum: adding a backend reason must fail FE typechecking until its explanation is
// written, rather than leaking a machine slug or silently showing a blank row.
const TRACE_REASON_LABEL: Record<ScheduleFactDTOReason, string> = {
  [ScheduleFactDTOReason.eligible]: "Passed the channel's safety and scope filters",
  [ScheduleFactDTOReason.over_ceiling]: "Refused above the audience ceiling",
  [ScheduleFactDTOReason.unrated]: "Refused because no usable rating was available",
  [ScheduleFactDTOReason.out_of_scope]: "Refused by the channel's era, genre, collection, or runtime scope",
  [ScheduleFactDTOReason.out_of_rule_scope]: "Not selected by the rule active at this moment",
  [ScheduleFactDTOReason.out_of_season]: "Benched outside its seasonal window",
  [ScheduleFactDTOReason.available]: "Available in the library",
  [ScheduleFactDTOReason.unavailable_pod_fill]: "Waiting for acquisition; filler holds its place",
  [ScheduleFactDTOReason.unavailable_coming_soon]: "Waiting for acquisition as a coming-soon slot",
  [ScheduleFactDTOReason.complete_selected]: "Included by the complete-series episode policy",
  [ScheduleFactDTOReason.highlights_selected]: "Selected as a series highlight",
  [ScheduleFactDTOReason.highlights_omitted]: "Omitted by the highlights selector",
  [ScheduleFactDTOReason.holiday_selected]: "Selected by the holiday episode policy",
  [ScheduleFactDTOReason.holiday_omitted]: "Omitted by the holiday episode policy",
  [ScheduleFactDTOReason.full_run_fallback]:
    "Kept by the safe full-run fallback because editorial evidence could not narrow the series",
  [ScheduleFactDTOReason.out_of_season_range]: "Outside the approved season range",
  [ScheduleFactDTOReason.sequential]: "Placed in approved sequential order",
  [ScheduleFactDTOReason.shuffle]: "Placed by the deterministic shuffle",
  [ScheduleFactDTOReason.syndication]: "Placed by the deterministic syndication deck",
  [ScheduleFactDTOReason.windowed_out]: "Rotated out of this rolling window",
  [ScheduleFactDTOReason.commercial_break]: "Inserted by the channel's commercial-break cadence",
};

// The scheduler's recorded decisions behind the previewed cycle, folded by default.
const TracePanel = ({ trace }: TracePanelProps) => {
  const [expanded, setExpanded] = useState(false);
  if (trace.recordedTotal === 0 && !trace.truncated) return null;
  const omitted = Math.max(0, trace.factTotal - trace.recordedTotal);
  return (
    <Disclosure
      label={`${trace.recordedTotal} recorded ${trace.recordedTotal === 1 ? "decision" : "decisions"}`}
      description={`${trace.ordering} · trace v${trace.version}`}
      expanded={expanded}
      onExpandedChange={setExpanded}
    >
      {omitted > 0 ? (
        <Stack
          borderBottomWidth={1}
          borderColor="borderDecorative"
          paddingHorizontal={12}
          paddingVertical={8}
        >
          <Text as="p" textRole="hint" tone="secondary">
            {omitted} additional {omitted === 1 ? "decision" : "decisions"} omitted by the trace bound.
          </Text>
        </Stack>
      ) : null}
      <Stack
        data-scroll="thin"
        divided
        maxHeight={288}
        overflowY="auto"
        render="ul"
        tabIndex={0}
        aria-label="Scheduler decisions"
      >
        {trace.facts.map((fact, i) => (
          <Stack
            // Repeated airings legitimately share key/title/reason; position + index keep rows distinct.
            // biome-ignore lint/suspicious/noArrayIndexKey: index disambiguates repeated trace facts
            key={`${fact.stage}-${fact.key ?? "gap"}-${fact.reason}-${fact.cyclePosition ?? "x"}-${i}`}
            paddingHorizontal={12}
            paddingVertical={8}
            gap="0.5"
            render="li"
          >
            <Text as="span" numberOfLines={1} textRole="compact" tone="primary">
              {fact.title || fact.key || "Commercial gap"}
            </Text>
            <Text as="span" textRole="hint" tone="secondary">
              {TRACE_REASON_LABEL[fact.reason]}
              {fact.cyclePosition !== undefined ? ` · cycle slot ${fact.cyclePosition + 1}` : ""}
            </Text>
          </Stack>
        ))}
      </Stack>
    </Disclosure>
  );
};

export { TracePanel };
