import { goDurationMinutes, pluralize } from "@loomarr/core/format";
import { CompactSelect, Stack, Text } from "@loomarr/design-system";
import { useCommittedDraft } from "@loomarr/ui";
import { useEffect } from "react";
import { AmountBox } from "../amount-box";
import type { DurationChoice, DurationChoiceFieldProps } from "./duration-choice-field.type";

const BREAK_LENGTH: DurationChoice = {
  id: "channel-break-duration",
  label: "Break length",
  customOption: "Custom length",
  customAriaLabel: "Custom break length in minutes",
  unit: { suffix: "m", minutes: 1, words: "minutes", describe: (n) => `${n} min` },
  min: 0.5,
  fallbackDefault: 2,
  help: "Loomarr automatically uses enough clips to fill this target. The minimum is 30 seconds.",
};

const COMMERCIAL_SPACING: DurationChoice = {
  id: "channel-commercial-spacing",
  label: "Repeat spacing · same commercial",
  customOption: "Custom spacing",
  customAriaLabel: "Custom commercial repeat spacing in hours",
  unit: { suffix: "h", minutes: 60, words: "hours", describe: (n) => pluralize(n, "hour") },
  min: 0,
  fallbackDefault: 4,
  help: "Minimum time before a commercial you saw on any channel airs again here. Loomarr first uses commercials from a nearby year, and repeats one sooner only when a break would otherwise run short.",
};

// One field for a channel duration that follows a default or overrides it. Break length uses it
// with deliberately no "off" sentinel: frequency owns whether a channel has breaks, keeping a
// zero duration from meaning two different things. Commercial spacing allows 0 (repeat freely).
const DurationChoiceField = ({
  choice,
  value,
  defaultValue,
  disabled,
  onChange,
}: DurationChoiceFieldProps) => {
  const { unit, min } = choice;
  const inUnit = (duration: string | undefined) => {
    const minutes = goDurationMinutes(duration);
    return minutes === undefined ? undefined : minutes / unit.minutes;
  };
  const mode = value === undefined ? "default" : "custom";
  const defaultAmount = inUnit(defaultValue) ?? choice.fallbackDefault;
  const { draft: customValue, editDraft: setCustomValue } = useCommittedDraft(
    String(inUnit(value) ?? defaultAmount),
  );

  useEffect(() => {
    const minutes = goDurationMinutes(value);
    if (minutes !== undefined) setCustomValue(String(minutes / unit.minutes));
  }, [value, unit.minutes, setCustomValue]);

  const options = [
    { value: "default", label: `Follow default (${unit.describe(defaultAmount)})` },
    { value: "custom", label: choice.customOption },
  ];

  const changeMode = (next: string) => {
    if (next === "default") onChange(undefined);
    if (next === "custom") {
      const parsed = Number(customValue);
      const nextValue = Number.isFinite(parsed) && parsed >= min ? parsed : defaultAmount;
      setCustomValue(String(nextValue));
      onChange(`${nextValue}${unit.suffix}`);
    }
  };

  const changeCustomValue = (next: string) => {
    setCustomValue(next);
    const parsed = Number(next);
    if (next.trim() !== "" && Number.isFinite(parsed) && parsed >= min) onChange(`${parsed}${unit.suffix}`);
  };

  const restoreValidValue = () => {
    const parsed = Number(customValue);
    if (customValue.trim() === "" || !Number.isFinite(parsed) || parsed < min) {
      setCustomValue(String(inUnit(value) ?? defaultAmount));
    }
  };

  return (
    <Stack gap="2" maxWidth={448}>
      <Text as="label" htmlFor={choice.id} textRole="label">
        {choice.label}
      </Text>
      <CompactSelect
        disabled={disabled}
        id={choice.id}
        label={choice.label}
        onValueChange={changeMode}
        options={options}
        value={mode}
      />
      {mode === "custom" && (
        <Stack align="center" direction="row" gap="inline">
          <AmountBox
            accessibilityLabel={choice.customAriaLabel}
            disabled={disabled}
            keyboardType="decimal-pad"
            onBlur={restoreValidValue}
            onChangeText={changeCustomValue}
            value={customValue}
          />
          <Text as="span" textRole="compact" tone="secondary">
            {unit.words}
          </Text>
        </Stack>
      )}
      <Text as="p" textRole="compact" tone="secondary">
        {choice.help}
      </Text>
    </Stack>
  );
};

export { BREAK_LENGTH, COMMERCIAL_SPACING, DurationChoiceField };
