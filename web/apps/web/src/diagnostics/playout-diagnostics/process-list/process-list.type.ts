import type { ProcessRunView } from "@loomarr/api/models/processRunView";
import type { useProcessVirtualizer } from "../use-process-virtualizer";

type ProcessListProps = ReturnType<typeof useProcessVirtualizer> & {
  runs: ProcessRunView[];
  selectedId?: string;
  onSelect: (id: string) => void;
};

export type { ProcessListProps };
