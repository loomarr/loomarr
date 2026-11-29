import { SettingUnit } from "@loomarr/api/models/settingUnit";
import type { DurationUnit } from "../duration-field";

// A Go duration string ("6h0m0s", "90s", "1h30m") as seconds; anything unreadable is zero.
const durationSeconds = (raw: string): number => {
  const factors: Record<string, number> = { h: 3600, m: 60, s: 1, ms: 0.001 };
  let seconds = 0;
  for (const match of raw.matchAll(/(-?\d+(?:\.\d+)?)(ms|h|m|s)/g)) {
    const factor = factors[match[2] ?? ""];
    if (factor !== undefined) seconds += Number(match[1]) * factor;
  }
  return Number.isFinite(seconds) ? seconds : 0;
};

const durationRaw = (seconds: number): string => `${Number(seconds.toFixed(3))}s`;

// A whole number of time, per its registry-declared unit: what one stored step is worth in seconds
// and the units it can be edited in. Only this unit and larger ones, so every edit stays whole.
const TIME_UNITS: Partial<Record<SettingUnit, { seconds: number; units: readonly DurationUnit[] }>> = {
  [SettingUnit.seconds]: { seconds: 1, units: ["days", "hours", "minutes", "seconds"] },
  [SettingUnit.hours]: { seconds: 3600, units: ["days", "hours"] },
};

export { durationRaw, durationSeconds, TIME_UNITS };
