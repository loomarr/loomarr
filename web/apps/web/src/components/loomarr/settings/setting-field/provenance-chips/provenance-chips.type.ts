import type { SettingFieldProps } from "../setting-field.type";

type ProvenanceChipsProps = Pick<SettingFieldProps, "entry" | "result" | "onEnvOverride"> & {
  label: string;
  pinned: boolean;
};

export type { ProvenanceChipsProps };
