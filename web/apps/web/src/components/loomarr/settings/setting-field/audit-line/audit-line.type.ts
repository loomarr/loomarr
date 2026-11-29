type AuditLineProps = {
  updatedAt: string;
  updatedBy?: string;
  updatedByYou?: boolean;
  shown: boolean;
  // A field laid out in two columns needs the line to cross both.
  spansRow: boolean;
};

export type { AuditLineProps };
