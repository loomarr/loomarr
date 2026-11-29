import { Details, Stack, Text } from "@loomarr/design-system";
import { ProposalOutlookDetails } from "../../proposal-outlook";
import { TroubleshootingDetails } from "../troubleshooting-details";
import { WhyTheseTitles } from "../why-these-titles";
import type { ReviewExplanationProps } from "./review-explanation.type";

const ReviewExplanation = ({
  proposal,
  status,
  assessment,
  assessmentPending,
  assessmentTimeZone,
}: ReviewExplanationProps) => (
  <Stack borderColor="borderDecorative" borderTopWidth={1} paddingTop={12}>
    <Details summary="How these suggestions were chosen" textRole="cardLabel" tone="secondary">
      <Stack gap="5" marginTop={16}>
        <WhyTheseTitles proposal={proposal} status={status} />

        {assessmentPending ? (
          <div role="status">
            <Text as="p" textRole="compact" tone="secondary">
              Updating what's ready to play…
            </Text>
          </div>
        ) : assessment ? (
          <ProposalOutlookDetails assessment={assessment} showDiagnostics={false} />
        ) : null}

        {(proposal.rationale || assessment || proposal.trace?.candidates?.length) && (
          <TroubleshootingDetails
            proposal={proposal}
            assessment={assessment}
            assessmentPending={assessmentPending}
            assessmentTimeZone={assessmentTimeZone}
          />
        )}
      </Stack>
    </Details>
  </Stack>
);

export { ReviewExplanation };
