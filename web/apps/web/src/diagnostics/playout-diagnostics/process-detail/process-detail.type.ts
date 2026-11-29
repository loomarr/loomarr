import type { ProcessRunView } from "@loomarr/api/models/processRunView";

type ProcessDetailProps = {
  run: ProcessRunView;
  onOpenChannel?: (id: string) => void;
};

export type { ProcessDetailProps };
