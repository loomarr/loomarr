import { CompactSelect, Stack } from "@loomarr/design-system";
import { useState } from "react";
import { DurationField } from "../duration-field";
import { durationRaw, durationSeconds } from "../duration-values";
import type { ScheduleControlProps } from "./schedule-control.type";

// The Custom choice offered after the registry's presets. It cannot collide with a preset: preset
// values are canonical setting values, and no setting accepts this word as one.
const CUSTOM_PRESET = "custom";

// The filler download schedule: the registry's presets, or a custom interval.
const ScheduleControl = ({
  entry,
  value,
  onChange,
  id,
  label,
  labelledBy,
  describedBy,
  disabledReason,
  invalid,
  pinned,
}: ScheduleControlProps) => {
  const [editingCustomSchedule, setEditingCustomSchedule] = useState(false);
  // The registry publishes presets in canonical form, so a resolved value matches by string.
  const presets = entry.presets ?? [];
  const matched = presets.find((option) => option.value === value);
  const preset = editingCustomSchedule || !matched ? CUSTOM_PRESET : matched.value;
  return (
    <Stack gap="inline">
      <CompactSelect
        aria-describedby={describedBy}
        aria-labelledby={labelledBy}
        disabled={disabledReason !== undefined}
        id={id}
        invalid={invalid}
        label={label}
        onValueChange={(next) => {
          if (next === CUSTOM_PRESET) {
            setEditingCustomSchedule(true);
            return;
          }
          setEditingCustomSchedule(false);
          onChange(next);
        }}
        options={[...presets, { label: "Custom", value: CUSTOM_PRESET }]}
        readOnly={pinned}
        value={preset}
      />
      {preset === CUSTOM_PRESET && (
        <DurationField
          amountLabel="Custom check interval"
          disabled={pinned || disabledReason !== undefined}
          label="Custom check interval"
          onSeconds={(seconds) => onChange(durationRaw(seconds))}
          seconds={durationSeconds(value)}
          units={["days", "hours", "minutes"]}
        />
      )}
    </Stack>
  );
};

export { ScheduleControl };
