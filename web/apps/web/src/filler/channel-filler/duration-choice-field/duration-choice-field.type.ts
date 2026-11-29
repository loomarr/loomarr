type DurationChoice = {
  id: string;
  label: string;
  customOption: string;
  customAriaLabel: string;
  // The unit the custom number is typed in, and its Go duration suffix.
  unit: { suffix: "m" | "h"; minutes: number; words: string; describe: (n: number) => string };
  min: number;
  // Shown when the default setting cannot be read.
  fallbackDefault: number;
  help: string;
};

type DurationChoiceFieldProps = {
  choice: DurationChoice;
  // A Go duration string ("2m0s", "4h"); undefined follows the default.
  value: string | undefined;
  defaultValue: string | undefined;
  disabled: boolean;
  onChange: (next: string | undefined) => void;
};

export type { DurationChoice, DurationChoiceFieldProps };
