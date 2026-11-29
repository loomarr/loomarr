import type { ProcessRunView } from "@loomarr/api/models/processRunView";

type ProcessListProps = {
  runs: ProcessRunView[];
  selectedId?: string;
  onSelect: (id: string) => void;
};

export type { ProcessListProps };
