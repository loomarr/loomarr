interface PolicyFieldProps {
  id: string;
  htmlFor?: string;
  label: string;
  help: string;
  overridden: boolean;
  onReset: () => void;
  wide?: boolean;
  children: React.ReactNode;
}

export type { PolicyFieldProps };
