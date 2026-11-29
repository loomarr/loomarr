import type { Proposal } from "@loomarr/api/models/proposal";
import type { ProposalStatus } from "../proposal-review.type";

type WhyTheseTitlesProps = {
  proposal: Proposal;
  status: ProposalStatus;
};

export type { WhyTheseTitlesProps };
