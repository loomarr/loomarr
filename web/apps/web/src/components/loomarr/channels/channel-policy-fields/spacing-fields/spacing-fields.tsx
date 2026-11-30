import { tidyGoDuration } from "@loomarr/core/format";
import { CommitField } from "@loomarr/ui";
import { isOverridden, type PolicyField as PolicyFieldName, resetField } from "@/lib/policy-overrides";
import { PolicyField } from "../policy-field";
import type { SpacingFieldsProps } from "./spacing-fields.type";

const asCount = (text: string) =>
  text.trim() === "" || /^\d+$/.test(text.trim()) ? undefined : "Enter a whole number, like 3";

// On save: pass the typed duration straight through (the backend accepts "24h"/"168h"),
// or undefined for blank — undefined returns to Loomarr's built-in spacing. Whitespace-only
// is treated as blank.
const durationOrUndefined = (v: string): string | undefined => {
  const trimmed = v.trim();
  return trimmed === "" ? undefined : trimmed;
};

// The three separation windows, each a Go-duration string whose blank means built-in spacing.
const DURATION_FIELDS = [
  {
    field: "movieNoRepeat",
    id: "policy-movie-norepeat",
    label: "Repeat spacing · same movie",
    help: "Minimum time before a movie repeats. Leave blank to use Loomarr's built-in spacing.",
  },
  {
    field: "episodeNoRepeat",
    id: "policy-episode-norepeat",
    label: "Repeat spacing · same episode",
    help: "Minimum time before an episode repeats. Leave blank to use Loomarr's built-in spacing.",
  },
  {
    field: "seriesMinGap",
    id: "policy-series-gap",
    label: "Repeat spacing · same series",
    help: "Minimum gap for another episode of the same series. Leave blank to use Loomarr's built-in spacing.",
  },
] as const satisfies readonly { field: PolicyFieldName; id: string; label: string; help: string }[];

// Repeat spacing — commit-on-blur duration strings, one field per window so each shows its own
// source and Reset. Series gap + block cap are the OTHER half of separation (§3). The relaxation
// ladder narrates them in Diagnostics ("series gap was 2h"), and these fields are what set them.
const SpacingFields = ({ policy, onChange }: SpacingFieldsProps) => {
  const separation = policy.separation;
  const source = (field: PolicyFieldName) => ({
    overridden: isOverridden(policy, field),
    onReset: () => onChange(resetField(policy, field)),
  });

  return (
    <>
      {DURATION_FIELDS.map(({ field, id, label, help }) => (
        <PolicyField key={field} id={id} htmlFor={id} label={label} help={help} {...source(field)}>
          <CommitField
            autoCapitalize="none"
            id={id}
            initial={tidyGoDuration(separation?.[field])}
            key={separation?.[field] ?? ""}
            placeholder="Use built-in"
            width={160}
            onCommit={(text) => {
              const next = durationOrUndefined(text);
              if (next === tidyGoDuration(separation?.[field]) || next === separation?.[field]) return;
              onChange({ ...policy, separation: { ...separation, [field]: next } });
            }}
          />
        </PolicyField>
      ))}

      <PolicyField
        id="policy-block-max"
        htmlFor="policy-block-max"
        label="Max from one series"
        help="How many in a row the same series may hold. Leave blank to use Loomarr's built-in limit."
        {...source("blockMax")}
      >
        <CommitField
          id="policy-block-max"
          initial={String(separation?.blockMax ?? "")}
          key={separation?.blockMax ?? ""}
          keyboardType="number-pad"
          placeholder="Use built-in"
          validate={asCount}
          width={160}
          onCommit={(text) => {
            // Blank clears the authored cap and returns to the built-in limit. `0` is
            // also resolved as built-in here, so there is no separate no-limit state.
            const raw = text.trim();
            const next = raw === "" ? undefined : Number(raw);
            if (next === separation?.blockMax) return;
            onChange({ ...policy, separation: { ...separation, blockMax: next } });
          }}
        />
      </PolicyField>
    </>
  );
};

export { SpacingFields };
