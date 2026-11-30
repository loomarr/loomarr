import { Action, Stack, Text } from "@loomarr/design-system";
import { CommitField, normalizeYearRanges, YearRangeListField } from "@loomarr/ui";
import { useState } from "react";
import { eraDates, eraOf } from "@/lib/era-dates";
import { datesMode, isOverridden, resetField } from "@/lib/policy-overrides";
import { PolicyField } from "../policy-field";
import type { DatesFieldsProps } from "./dates-fields.type";

// A blank passes (it clears the bound); anything else that is not a year is held back with the
// reason.
const asYear = (text: string) =>
  text.trim() === "" || /^\d{4}$/.test(text.trim()) ? undefined : "Enter a year, like 1985";

// One date axis: its title over the shared range list.
const DateAxisEditor = ({
  label,
  ranges,
  onChange,
}: {
  label: string;
  ranges: { from: number; to: number }[];
  onChange: (next: { from: number; to: number }[]) => void;
}) => (
  <Stack borderColor="borderDecorative" borderRadius={6} borderWidth={1} gap="inline" padding={12}>
    <Stack align="center" direction="row" gap="control" justify="between">
      <Text textRole="label">{label}</Text>
    </Stack>
    <YearRangeListField emptyText="No date requirement." label={label} onChange={onChange} ranges={ranges} />
  </Stack>
);

// Dates — ONE stored scope (#1883). Era mode is two commit-on-blur year inputs (blank on either
// side means unbounded, not 0) written to all three axes; the per-axis editor holds anything an
// era cannot express. Spans both columns.
const DatesFields = ({ policy, onChange }: DatesFieldsProps) => {
  // The era is read back from era-shaped dates: the backend stores and returns only `dates`.
  const dates = policy.scope?.dates;
  const era = eraOf(dates);
  // Era is the simple mode of the dates editor (#1877 decision 2): shown whenever the dates are
  // era-shaped or empty. Anything an era cannot express needs the per-axis editor. The operator
  // can also open the per-axis editor on purpose; a reset to default returns to Era.
  const [axesRequested, setAxesRequested] = useState(false);
  const eraShaped = datesMode(dates) === "era";
  const showAxes = !eraShaped || axesRequested;

  if (!showAxes) {
    return (
      // The keys remount the field on a mode switch, so nothing carries from one editor to the other.
      <PolicyField
        key="era"
        id="policy-dates"
        label="Era"
        help="Restrict content to titles released in this range. Leave blank for no restriction."
        wide
        overridden={isOverridden(policy, "dates")}
        onReset={() => onChange(resetField(policy, "dates"))}
      >
        <Stack
          align="end"
          aria-labelledby="policy-dates-label"
          direction="row"
          gap="control"
          role="group"
          wrap
        >
          {/* Keyed on the stored value: a reset or any outside change re-seeds the box instead
              of leaving the old year on screen. */}
          <CommitField
            id="policy-era-from"
            initial={String(era?.from ?? "")}
            key={`from-${era?.from ?? ""}`}
            keyboardType="number-pad"
            label="From year"
            maxLength={4}
            validate={asYear}
            onCommit={(text) => {
              const next = text.trim() === "" ? undefined : Number(text);
              if (next === era?.from) return;
              const { dates: _dates, ...scope } = policy.scope ?? {};
              const nextDates = eraDates({ ...era, from: next });
              onChange({
                ...policy,
                scope: { ...scope, ...(nextDates ? { dates: nextDates } : {}) },
              });
            }}
            placeholder="Any"
            width={112}
          />
          <CommitField
            id="policy-era-to"
            initial={String(era?.to ?? "")}
            key={`to-${era?.to ?? ""}`}
            keyboardType="number-pad"
            label="To year"
            maxLength={4}
            validate={asYear}
            onCommit={(text) => {
              const next = text.trim() === "" ? undefined : Number(text);
              if (next === era?.to) return;
              const { dates: _dates, ...scope } = policy.scope ?? {};
              const nextDates = eraDates({ ...era, to: next });
              onChange({
                ...policy,
                scope: { ...scope, ...(nextDates ? { dates: nextDates } : {}) },
              });
            }}
            placeholder="Any"
            width={112}
          />
          {/* Lifted 10 px so the line sits level with the year boxes' text, not their bottom edge. */}
          <Action
            layout="text"
            onPress={() => setAxesRequested(true)}
            style={{ marginBottom: 10 }}
            variant="ghost"
          >
            Use separate date windows
          </Action>
        </Stack>
      </PolicyField>
    );
  }

  return (
    <PolicyField
      key="axes"
      id="policy-dates"
      label="Programming dates"
      help="Separate movie-release, series-premiere and episode-airing windows. Ranges are inclusive and never fill a gap between them."
      wide
      overridden={isOverridden(policy, "dates")}
      onReset={() => {
        setAxesRequested(false);
        onChange(resetField(policy, "dates"));
      }}
    >
      <Text as="p" textRole="hint" tone="secondary">
        Movie release and series premiere filter titles; episode airing filters individual episodes.
      </Text>
      {(
        [
          ["Movie release", "movieRelease"],
          ["Series premiere", "seriesPremiere"],
          ["Episode airing", "seriesAiring"],
        ] as const
      ).map(([label, axis]) => (
        <DateAxisEditor
          key={axis}
          label={label}
          ranges={normalizeYearRanges(dates?.[axis])}
          onChange={(nextAxis) => {
            const nextDates = { ...dates, [axis]: nextAxis.length ? nextAxis : undefined };
            const hasDates = Object.values(nextDates).some(
              (ranges) => Array.isArray(ranges) && ranges.length > 0,
            );
            const { dates: _dates, ...scope } = policy.scope ?? {};
            // Editing an axis keeps this editor open even if the windows happen to line up
            // again, so the field does not swap under the operator mid-edit.
            setAxesRequested(true);
            onChange({
              ...policy,
              scope: { ...scope, ...(hasDates ? { dates: nextDates } : {}) },
            });
          }}
        />
      ))}
      {/* Back to Era only while that loses nothing: the windows are identical or empty. */}
      {eraShaped && (
        <Action layout="text" onPress={() => setAxesRequested(false)} alignSelf="flex-start" variant="ghost">
          Use a single era
        </Action>
      )}
    </PolicyField>
  );
};

export { DatesFields };
