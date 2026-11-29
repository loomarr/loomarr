import type { SettingEntry } from "@loomarr/api/models/settingEntry";

type FieldNotesProps = {
  id: string;
  doc?: SettingEntry["doc"];
  caution?: SettingEntry["caution"];
  disabledReason?: string;
};

export type { FieldNotesProps };
