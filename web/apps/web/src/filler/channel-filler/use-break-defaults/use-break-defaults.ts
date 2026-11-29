import * as settingsApi from "@loomarr/api/endpoints/settings";
import { SettingKey } from "@loomarr/api/models/settingKey";
import { unwrap } from "@loomarr/api/unwrap";

// Global inherited break defaults. Read from the settings list rather than added to a channel
// DTO: they are global knobs, and the section is admin-only.
// ⚠ `retry: false` for the same reason the coverage query uses it — a filler-less install
// answers 501 and three retries is console noise for a state that simply renders nothing.
const useBreakDefaults = () => {
  const settings = settingsApi.useSettingsList({ query: { retry: false } });
  const entries = unwrap(settings.data, (b) => b.settings) ?? [];
  const settingValue = (key: SettingKey) => entries.find((e) => e.key === key)?.value;

  const breaksEntry = entries.find((e) => e.key === SettingKey.FillerBreaksPerHour);
  // A whole number of seconds; the field reads durations, so it gets the seconds unit.
  const spacingSeconds = settingValue(SettingKey.FillerCooldownSeconds);

  return {
    breaksPerHour: breaksEntry ? Number(breaksEntry.value) : undefined,
    breakDuration: settingValue(SettingKey.FillerBreakDuration),
    commercialSpacing: spacingSeconds ? `${spacingSeconds}s` : undefined,
    homeCountry: settingValue(SettingKey.FillerHomeCountry),
    homePlace: settingValue(SettingKey.FillerHomePlace),
  };
};

export { useBreakDefaults };
