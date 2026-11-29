import { CompactSelect, Stack, Text, TextLink } from "@loomarr/design-system";
import { useCommittedDraft } from "@loomarr/ui";
import { Link } from "@tanstack/react-router";
import { useEffect } from "react";
import { AmountBox } from "../amount-box";
import type { BreakFrequencyFieldProps } from "./break-frequency-field.type";

// The persisted pointer has three meaningful states. This field owns that encoding so the
// surrounding page can speak in operator choices rather than nil/zero sentinel values.
const BreakFrequencyField = ({ value, defaultValue, disabled, onChange }: BreakFrequencyFieldProps) => {
  const mode = value === undefined ? "default" : value === 0 ? "off" : "custom";
  const seed = defaultValue != null && defaultValue > 0 ? defaultValue : 1;
  const { draft: customValue, editDraft: setCustomValue } = useCommittedDraft(
    String(value != null && value > 0 ? value : seed),
  );

  useEffect(() => {
    if (value != null && value > 0) setCustomValue(String(value));
  }, [value, setCustomValue]);

  const defaultLabel =
    defaultValue === 0
      ? "Follow default (no breaks)"
      : defaultValue != null
        ? `Follow default (${defaultValue} per hour)`
        : "Follow default";
  const options = [
    { value: "default", label: defaultLabel },
    { value: "off", label: "No commercial breaks" },
    { value: "custom", label: "Custom frequency" },
  ];

  const changeMode = (next: string) => {
    if (next === "default") onChange(undefined);
    if (next === "off") onChange(0);
    if (next === "custom") {
      const remembered = Number(customValue);
      const nextValue = Number.isInteger(remembered) && remembered >= 1 ? remembered : seed;
      setCustomValue(String(nextValue));
      onChange(nextValue);
    }
  };

  const changeCustomValue = (next: string) => {
    setCustomValue(next);
    const parsed = Number(next);
    if (Number.isInteger(parsed) && parsed >= 1) onChange(parsed);
  };

  const restoreValidValue = () => {
    const parsed = Number(customValue);
    if (!Number.isInteger(parsed) || parsed < 1) setCustomValue(String(value && value > 0 ? value : seed));
  };

  return (
    <Stack gap="2" maxWidth={448}>
      <Text as="label" htmlFor="channel-break-frequency" textRole="label">
        Break frequency
      </Text>
      <CompactSelect
        disabled={disabled}
        id="channel-break-frequency"
        label="Break frequency"
        onValueChange={changeMode}
        options={options}
        value={mode}
      />
      {mode === "custom" && (
        <Stack align="center" direction="row" gap="inline">
          <AmountBox
            accessibilityLabel="Custom breaks per program hour"
            disabled={disabled}
            keyboardType="number-pad"
            onBlur={restoreValidValue}
            onChangeText={changeCustomValue}
            value={customValue}
          />
          <Text as="span" textRole="compact" tone="secondary">
            breaks per program hour
          </Text>
        </Stack>
      )}
      <Text as="p" textRole="compact" tone="secondary">
        How often this channel pauses for filler. Manage the inherited value in{" "}
        <TextLink render={<Link to="/settings/defaults" />} tone="primary" underline="hover">
          Channel defaults
        </TextLink>
        .
      </Text>
    </Stack>
  );
};

export { BreakFrequencyField };
