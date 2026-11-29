import { SettingKind } from "@loomarr/api/models/settingKind";
import { SettingPresentation } from "@loomarr/api/models/settingPresentation";
import type { SettingPreset } from "@loomarr/api/models/settingPreset";
import { CompactSelect, Field, Surface, Toggle } from "@loomarr/design-system";
import { NumberField } from "@loomarr/ui";
import type { ComponentProps } from "react";
import { languageName } from "@/lib/languages";
import { CronField } from "../cron-field";
import { DurationField } from "../duration-field";
import { durationRaw, durationSeconds, TIME_UNITS } from "../duration-values";
import { ScheduleControl } from "../schedule-control";
import { WithUnit } from "../with-unit";
import type { SettingControlProps } from "./setting-control.type";

const keyboardFor = (kind: SettingKind): ComponentProps<typeof Field>["keyboardType"] => {
  if (kind === SettingKind.int) return "number-pad";
  if (kind === SettingKind.url) return "url";
  return "default";
};

const byteParts = (raw: string): { amount: number; unit: "MiB" } => {
  const bytes = Number(raw);
  if (!Number.isFinite(bytes)) return { amount: 0, unit: "MiB" };
  return { amount: Number((bytes / 1024 ** 2).toFixed(2)), unit: "MiB" };
};

// The control the registry's `kind` and `presentation` pick for one setting. A pinned value takes
// `readOnly` where the control has it, so it shows at full strength (#2759).
const SettingControl = (props: SettingControlProps) => {
  const { entry, value, onChange, id, label, labelledBy, describedBy, disabledReason, invalid, pinned } =
    props;
  if (entry.kind === SettingKind.bool) {
    if (entry.presentation === SettingPresentation.switch) {
      return (
        <Toggle
          kind="switch"
          id={id}
          label={label}
          labelHidden
          checked={value === "true"}
          disabled={pinned || disabledReason !== undefined}
          aria-describedby={describedBy}
          onCheckedChange={(checked) => onChange(String(checked))}
        />
      );
    }
    return (
      <Toggle
        id={id}
        label={label}
        labelHidden
        checked={value === "true"}
        disabled={pinned || disabledReason !== undefined}
        aria-describedby={describedBy}
        onCheckedChange={(checked) => onChange(String(checked))}
      />
    );
  }
  if (entry.kind === SettingKind.enum) {
    return (
      <CompactSelect
        aria-describedby={describedBy}
        aria-labelledby={labelledBy}
        disabled={disabledReason !== undefined}
        id={id}
        invalid={invalid}
        label={label}
        onValueChange={onChange}
        // Prefer the registry-owned {value,label} options (config-design §5) so the dropdown
        // shows "OpenAI"/"Emby", not the raw stored value. Fall back to the bare value list for
        // any enum that ships no labels.
        options={entry.enumOptions ?? (entry.enum ?? []).map((v) => ({ value: v, label: v }))}
        readOnly={pinned}
        value={value}
      />
    );
  }
  if (entry.presentation === SettingPresentation.filler_download_schedule) {
    return <ScheduleControl {...props} />;
  }
  if (entry.kind === SettingKind.cron) {
    return (
      <CronField
        id={id}
        label={label}
        value={value}
        presets={entry.presets ?? []}
        onChange={onChange}
        disabled={disabledReason !== undefined}
        readOnly={pinned}
        invalid={invalid}
        describedBy={describedBy}
        labelledBy={labelledBy}
      />
    );
  }
  if (entry.kind === SettingKind.duration) {
    return (
      <DurationField
        describedBy={describedBy}
        disabled={pinned || disabledReason !== undefined}
        id={id}
        invalid={invalid}
        label={label}
        labelledBy={labelledBy}
        onSeconds={(seconds) => onChange(durationRaw(seconds))}
        seconds={durationSeconds(value)}
        units={["days", "hours", "minutes", "seconds"]}
      />
    );
  }
  const timeUnit = entry.kind === SettingKind.int && entry.unit ? TIME_UNITS[entry.unit] : undefined;
  if (timeUnit) {
    const stored = Number(value);
    return (
      <DurationField
        describedBy={describedBy}
        disabled={pinned || disabledReason !== undefined}
        id={id}
        invalid={invalid}
        label={label}
        labelledBy={labelledBy}
        onSeconds={(seconds) => onChange(String(Math.round(seconds / timeUnit.seconds)))}
        seconds={(Number.isFinite(stored) ? stored : 0) * timeUnit.seconds}
        units={timeUnit.units}
      />
    );
  }
  if (
    entry.kind === SettingKind.string &&
    (entry.presentation === SettingPresentation.timezone ||
      entry.presentation === SettingPresentation.language)
  ) {
    // The server's choices, never free text. A pinned or stored value outside them (a legacy zone
    // name, a rare language) is still shown as chosen rather than silently swapped for another.
    const presets = entry.presets ?? [];
    const choices = presets.some((option) => option.value === value)
      ? presets
      : [...presets, { value, label: value }];
    // Language names are interface copy, localized from CLDR; the registry's labels are codes.
    const optionLabel = (option: SettingPreset) =>
      entry.presentation === SettingPresentation.language && option.value
        ? languageName(option.value)
        : option.label;
    return (
      <CompactSelect
        aria-describedby={describedBy}
        aria-labelledby={labelledBy}
        disabled={pinned || disabledReason !== undefined}
        id={id}
        invalid={invalid}
        label={label}
        onValueChange={onChange}
        options={choices.map((option) => ({ value: option.value, label: optionLabel(option) }))}
        value={value}
      />
    );
  }
  if (entry.presentation === SettingPresentation.bytes) {
    const current = byteParts(value);
    return (
      <WithUnit unit={current.unit}>
        <NumberField
          amount={current.amount}
          aria-describedby={describedBy}
          aria-labelledby={labelledBy}
          disabled={disabledReason !== undefined}
          id={id}
          invalid={invalid}
          onAmount={(amount) => onChange(String(Math.round(amount * 1024 ** 2)))}
          readOnly={pinned}
        />
      </WithUnit>
    );
  }
  const input = (
    <Surface backgroundColor="transparent" borderWidth={0} flexGrow={1} flexShrink={1} minWidth={0}>
      <Field
        aria-describedby={describedBy}
        aria-labelledby={labelledBy}
        autoCapitalize="none"
        autoComplete={entry.secret ? "new-password" : "off"}
        autoCorrect={false}
        disabled={disabledReason !== undefined}
        id={id}
        invalid={invalid}
        keyboardType={keyboardFor(entry.kind)}
        onChangeText={onChange}
        placeholder={entry.secret && entry.set ? "Enter a new value to replace" : undefined}
        readOnly={pinned}
        secureTextEntry={entry.secret}
        value={value}
      />
    </Surface>
  );
  // The registry declares what a plain number counts; "50" alone does not say GiB.
  return entry.unit ? <WithUnit unit={entry.unit}>{input}</WithUnit> : input;
};

export { SettingControl };
