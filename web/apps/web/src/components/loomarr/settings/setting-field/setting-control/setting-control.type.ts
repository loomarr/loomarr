import type { SettingEntry } from "@loomarr/api/models/settingEntry";

type SettingControlProps = {
  entry: SettingEntry;
  value: string;
  onChange: (value: string) => void;
  id: string;
  label: string;
  labelledBy?: string;
  describedBy?: string;
  disabledReason?: string;
  invalid: boolean;
  pinned: boolean;
};

export type { SettingControlProps };
