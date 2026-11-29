import type { Intent } from "@loomarr/api/models/intent";
import type { ProposalJourneyFailureDTO } from "@loomarr/api/models/proposalJourneyFailureDTO";
import type { ProposalJourneyProgressDTO } from "@loomarr/api/models/proposalJourneyProgressDTO";
import type { ProposalJourneyProposalDTO } from "@loomarr/api/models/proposalJourneyProposalDTO";
import type { SuggestionEventPhase } from "@loomarr/core/events";

interface SuggestionRun {
  // Stable durable identity shared by generation, revision, reload recovery and
  // the pending local review delta.
  jobId?: string;
  // The live phase from the SSE stream, or undefined before anything is running.
  phase?: SuggestionEventPhase;
  // The tool-loop round the phase belongs to (1-based; undefined outside the loop).
  // Phases repeat as the model alternates thinking and searching, so this is what tells
  // a viewer a slow run is still advancing.
  round?: number;
  // The server's live snapshot while generating: real stage, search terms, streamed picks.
  progress?: ProposalJourneyProgressDTO;
  // The proposal the run produced, once it exists.
  proposal?: ProposalJourneyProposalDTO;
  // Bounded, requester-safe failure guidance from the authoritative Journey.
  failure?: ProposalJourneyFailureDTO;
  // The server-owned request. Keeping it here lets an authorized edit return to the
  // form without throwing away constraints that were part of the failed request.
  intent?: Intent;
  // Server-authorized actions; the UI does not reconstruct retry or settings policy.
  actions: string[];
  // True from submit until the run reaches a terminal phase.
  isRunning: boolean;
  // True when the run reached the terminal `failed` phase without producing a proposal.
  // Distinct from `error`: `error` is a failure of the SUBMIT request (the job never
  // started); `failed` is a job that started, ran, and errored mid-flight (e.g. the LLM
  // is unreachable). The submit succeeds (200 + jobId) in that case, so `error` stays
  // null and only this flag surfaces the runtime failure — without it the panel silently
  // drops back to an empty form.
  failed: boolean;
  error?: unknown;
  start: (intent: Intent) => void;
  // Refresh the current review without changing its durable Job identity. The
  // submitted Proposal remains available until the replacement succeeds.
  revise: (intent: Intent) => void;
  retry: () => void;
  // Authorized recovery retains the server-owned intent; a fresh start discards it.
  reset: (preserveIntent?: boolean) => void;
  // Jump straight to polling an already-recorded Job (manual/AI-off builder, #1817): the
  // builder's own submit already created the Proposal server-side, so this is NOT another
  // submit — it is the same deep-link resumption `initialJobId` gives a reloaded tab.
  resume: (jobId: string) => void;
}

// Which Proposal Job the run follows. The caller owns it; the run reports a new one.
interface SuggestionRunJob {
  jobId?: string;
  onJob: (jobId: string) => unknown;
}

export type { SuggestionRun, SuggestionRunJob };
