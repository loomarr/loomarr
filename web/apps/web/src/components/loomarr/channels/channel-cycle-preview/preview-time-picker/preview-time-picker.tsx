import { guideWallClock, guideWallTime } from "@loomarr/core/guide";
import { Action, DateField, Stack } from "@loomarr/design-system";
import { nextMonthDayAt, nextWeekdayAt } from "../time-presets";
import type { PreviewTimePickerProps } from "./preview-time-picker.type";

interface TimePreset {
  label: string;
  at: (timeZone?: string) => string;
}

// A quick-pick preset: label + a function from "now" to the RFC3339 `at` it produces.
const TIME_PRESETS: TimePreset[] = [
  { label: "Now", at: () => "" },
  { label: "Sat 9am", at: (tz) => nextWeekdayAt(6, 9, new Date(), tz).toISOString() },
  { label: "Weekday primetime", at: (tz) => nextWeekdayAt(2, 20, new Date(), tz).toISOString() },
  { label: "Christmas morning", at: (tz) => nextMonthDayAt(11, 25, 9, new Date(), tz).toISOString() },
  { label: "Halloween night", at: (tz) => nextMonthDayAt(9, 31, 20, new Date(), tz).toISOString() },
];

// toDatetimeLocalValue / fromDatetimeLocalValue — convert between an RFC3339 `at` string and
// the value a datetime-local field wants and produces (no zone suffix, minute precision). The
// field reads in the household's wall clock, the clock the server evaluates the preview on, so
// "Saturday 9am" means 9am at home even from a phone in another zone. An undefined zone (not yet
// read) is the device's own.
const pad = (n: number) => String(n).padStart(2, "0");

const toDatetimeLocalValue = (at: string, timeZone?: string): string => {
  const ms = at ? Date.parse(at) : Number.NaN;
  if (Number.isNaN(ms)) return "";
  const w = guideWallClock(ms, timeZone);
  return `${w.year}-${pad(w.month)}-${pad(w.day)}T${pad(w.hour)}:${pad(w.minute)}`;
};

const fromDatetimeLocalValue = (v: string, timeZone?: string): string => {
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/.exec(v);
  if (!m) return "";
  const [year, month, day, hour, minute] = m.slice(1).map(Number) as [number, number, number, number, number];
  return new Date(guideWallTime(year, month, day, hour, minute, timeZone)).toISOString();
};

// The moment being previewed: a date-time field plus quick picks. "" means now.
const PreviewTimePicker = ({ at, timeZone, onValueChange }: PreviewTimePickerProps) => (
  <Stack align="end" direction="row" gap="control" wrap>
    <DateField
      id="cycle-preview-at"
      kind="datetime"
      label="At"
      onValueChange={(value) => onValueChange(fromDatetimeLocalValue(value, timeZone))}
      value={toDatetimeLocalValue(at, timeZone)}
      width={224}
    />
    <Stack direction="row" gap="1.5" paddingBottom={2} wrap>
      {TIME_PRESETS.map((preset) => (
        <Action key={preset.label} onPress={() => onValueChange(preset.at(timeZone))} variant="outline">
          {preset.label}
        </Action>
      ))}
    </Stack>
  </Stack>
);

export { PreviewTimePicker };
