import type { Assessment } from "@loomarr/api/models/assessment";
import type { Proposal } from "@loomarr/api/models/proposal";
import type { ProposalStatus } from "../proposal-review.type";

type ReviewExplanationProps = {
  proposal: Proposal;
  status: ProposalStatus;
  assessment: Assessment | undefined;
  assessmentPending: boolean;
  assessmentTimeZone: string | undefined;
};

export type { ReviewExplanationProps };
