import type { Assessment } from "@loomarr/api/models/assessment";
import type { Proposal } from "@loomarr/api/models/proposal";

type TroubleshootingDetailsProps = {
  proposal: Proposal;
  assessment: Assessment | undefined;
  assessmentPending: boolean;
  assessmentTimeZone: string | undefined;
};

export type { TroubleshootingDetailsProps };
