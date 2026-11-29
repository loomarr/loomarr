import type { ChannelDTOStrategy } from "@loomarr/api/models/channelDTOStrategy";
import { CompactSelect, Grid, Text } from "@loomarr/design-system";
import { CommitField } from "@loomarr/ui";
import { describePlayOrder, INHERIT_PLAY_ORDER_LABEL, PLAY_ORDER_LABEL } from "@/lib/play-order-copy";
import { isOverridden, type PolicyField as PolicyFieldName, resetField } from "@/lib/policy-overrides";
import type { ChannelPolicyFieldsProps } from "./channel-policy-fields.type";
import { DatesFields } from "./dates-fields";
import { PolicyField } from "./policy-field";
import { SpacingFields } from "./spacing-fields";

// What the number box takes. A blank always passes (it clears the override); anything else that is
// not minutes is held back with the reason, never sent as NaN (which the wire spells null,
// silently clearing the limit).
const asMinutes = (text: string) =>
  text.trim() === "" || (Number.isFinite(Number(text)) && Number(text) >= 0)
    ? undefined
    : "Enter minutes as a number, like 90";

// ChannelPolicyFields — a ChannelPolicy as plain-language editable chips (programming-design
// §8). Controlled: the parent holds `policy` and persists whatever this calls `onChange`
// with. What the scheduler had to ease is the channel's read-only `findings`, not policy, so
// nothing here renders or edits it. A field left blank
// clears the authored override; its effective behavior is field-specific and named below.

// Keyed on the generated enum, so a strategy the server adds fails to compile until it is named.
const STRATEGY_LABELS: Record<ChannelDTOStrategy, string> = {
  sequential: "In order",
  shuffle: "Shuffled",
  time_slot: "Time slots",
};

// Channel.Strategy is a stored create-time fallback, not a second operator-facing order knob.
// Name its resolved value inside the one policy control so "inherit" never asks the operator to
// remember which similarly-named setting it refers to.
const orderingOptions = (strategy?: ChannelDTOStrategy): { value: string; label: string }[] => [
  {
    value: "inherit",
    label: strategy
      ? `${INHERIT_PLAY_ORDER_LABEL} (${STRATEGY_LABELS[strategy] ?? strategy})`
      : INHERIT_PLAY_ORDER_LABEL,
  },
  ...Object.entries(PLAY_ORDER_LABEL).map(([value, label]) => ({ value, label })),
];

const UNRATED_OPTIONS: { value: string; label: string }[] = [
  { value: "default", label: "Automatic" },
  { value: "exclude", label: "Skip unrated" },
  { value: "allow", label: "Allow unrated" },
];

const CEILING_OPTIONS: { value: string; label: string }[] = [
  { value: "none", label: "No limit" },
  { value: "TV-Y", label: "TV-Y" },
  { value: "TV-Y7", label: "TV-Y7" },
  { value: "TV-G", label: "TV-G" },
  { value: "TV-PG", label: "TV-PG" },
  { value: "TV-14", label: "TV-14" },
  { value: "TV-MA", label: "TV-MA" },
  { value: "G", label: "G" },
  { value: "PG", label: "PG" },
  { value: "PG-13", label: "PG-13" },
  { value: "R", label: "R" },
];

const ChannelPolicyFields = ({ policy, onChange, show, strategy, cycle }: ChannelPolicyFieldsProps) => {
  // The mode that will actually run, for the consequence line: the policy's own choice, else
  // what the scheduler resolved for "use channel strategy" (cycle.ordering), else the strategy.
  const effectiveOrdering = policy.ordering || cycle?.ordering || strategy || "";
  const orderConsequence = describePlayOrder(effectiveOrdering, cycle);
  // Split for the Programming surface's blocks (§12): scope = audience ceiling + dates ("What
  // plays"); ordering = ordering + spacing ("How it's ordered"). Omitted = show everything.
  const showScope = show !== "ordering";
  const showOrdering = show !== "scope";

  // Every field reads its source and resets through the same sentinel table the summary counts.
  const source = (field: PolicyFieldName) => ({
    overridden: isOverridden(policy, field),
    onReset: () => onChange(resetField(policy, field)),
  });

  return (
    // A responsive 2-column field grid (was a 1-wide stack): the Selects and single inputs sit
    // side by side, while the dates editor spans the full width. gap-x for columns, gap-y for rows.
    <Grid columnGap="4" columns={{ base: 1, sm: 2 }} rowGap="5">
      {/* Ordering — empty string means "inherit the channel's Strategy"; the select names that
          choice "inherit". */}
      {showOrdering && (
        <PolicyField
          id="policy-ordering"
          htmlFor="policy-ordering"
          label="Play order"
          help="The channel's normal play order. In order plays the list start to finish and starts over. Shuffled plays a random mix. Syndication deals the list like a deck of cards, so everything plays once before anything repeats. Scheduled rules can temporarily override it."
          {...source("ordering")}
        >
          <CompactSelect
            aria-describedby={orderConsequence ? "policy-ordering-consequence" : undefined}
            id="policy-ordering"
            label="Play order"
            onValueChange={(v) => onChange({ ...policy, ordering: v === "inherit" ? "" : v })}
            options={orderingOptions(strategy)}
            value={policy.ordering || "inherit"}
          />
          {orderConsequence && (
            <Text as="p" id="policy-ordering-consequence" textRole="caption" tone="muted">
              {orderConsequence}
            </Text>
          )}
        </PolicyField>
      )}

      {/* Audience ceiling — a safety limit, never relaxed by the ladder (§8), so the
          help says so explicitly rather than leaving that guarantee implicit. */}
      {showScope && (
        <PolicyField
          id="policy-ceiling"
          htmlFor="policy-ceiling"
          label="Audience ceiling"
          help="Content stays at or below this, a safety limit Loomarr never loosens."
          {...source("ceiling")}
        >
          <CompactSelect
            id="policy-ceiling"
            label="Audience ceiling"
            onValueChange={(v) =>
              // The server's answer belongs to the old ceiling, so it goes with it.
              onChange({
                ...policy,
                automaticUnrated: undefined,
                audience: { ...policy.audience, ceiling: v === "none" ? "" : v },
              })
            }
            options={CEILING_OPTIONS}
            value={policy.audience?.ceiling || "none"}
          />
        </PolicyField>
      )}

      {/* Unrated titles — the safety PAIR to the ceiling: the gate is always enforced (and
          reported in the exclusion report), so an operator who sees "3 skipped: unrated" needs
          this to say "allow them".
          Sits beside the ceiling because its default is DERIVED from it. */}
      {showScope && (
        <PolicyField
          id="policy-unrated"
          htmlFor="policy-unrated"
          label="Unrated titles"
          help="Titles with no content rating. Automatic follows the ceiling: strict for a kids ceiling, permissive otherwise."
          {...source("unrated")}
        >
          <CompactSelect
            id="policy-unrated"
            label="Unrated titles"
            onValueChange={(v) =>
              onChange({
                ...policy,
                audience: { ...policy.audience, unrated: v === "default" ? "" : v },
              })
            }
            // "Automatic" alone is not actionable — the operator cannot tell which way it falls
            // without knowing the kids-ceiling rule. Naming the current resolution turns it into a
            // real choice.
            options={UNRATED_OPTIONS.map((o) =>
              o.value === "default" && policy.automaticUnrated
                ? {
                    ...o,
                    label: `${o.label}: ${policy.automaticUnrated === "exclude" ? "skipped" : "allowed"}`,
                  }
                : o,
            )}
            value={policy.audience?.unrated || "default"}
          />
        </PolicyField>
      )}

      {showScope && <DatesFields onChange={onChange} policy={policy} />}

      {/* Longest programme — the backend filters on runtimeMax, and this is the field that
          sets it. Useful for a channel
          that should stay to half-hour episodes and never pull in a three-hour film. */}
      {showScope && (
        <PolicyField
          id="policy-runtime-max"
          htmlFor="policy-runtime-max"
          label="Longest programme"
          help="Skip anything longer than this. Leave blank for no limit."
          {...source("runtimeMax")}
        >
          {/* MINUTES in the field, SECONDS on the wire (schedule.ScopePolicy.RuntimeMax is
              seconds, 0 = unbounded). Nobody thinks about programme length in seconds, and
              a raw seconds box would invite "90" meaning a minute and a half. */}
          <CommitField
            id="policy-runtime-max"
            initial={policy.scope?.runtimeMax ? String(Math.round(policy.scope.runtimeMax / 60)) : ""}
            key={policy.scope?.runtimeMax ?? 0}
            keyboardType="number-pad"
            placeholder="e.g. 90"
            validate={asMinutes}
            width={112}
            onCommit={(text) => {
              const raw = text.trim();
              // Blank and 0 both mean unbounded, and the wire spells that 0 — so a cleared
              // field must send 0, not undefined, or the omitempty drops it and the old
              // value survives the merge.
              const next = raw === "" ? 0 : Math.max(0, Math.round(Number(raw) * 60));
              if (next === (policy.scope?.runtimeMax ?? 0)) return;
              onChange({ ...policy, scope: { ...policy.scope, runtimeMax: next } });
            }}
          />
        </PolicyField>
      )}

      {showOrdering && <SpacingFields onChange={onChange} policy={policy} />}
    </Grid>
  );
};

export { ChannelPolicyFields };
