import type { ProcessRunView } from "@loomarr/api/models/processRunView";

type OutputResult = {
  text: string;
  discarded: number;
  truncated: boolean;
};

type ProcessOutputProps = { run: ProcessRunView };

export type { OutputResult, ProcessOutputProps };
