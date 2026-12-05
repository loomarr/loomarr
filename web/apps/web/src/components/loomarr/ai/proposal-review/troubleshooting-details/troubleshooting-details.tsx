import { Details, Stack, Text } from "@loomarr/design-system";
import {
  friendlyCandidateName,
  friendlyProposalRationale,
} from "@/components/loomarr/ai/suggestion-language";
import { ProposalOutlookDiagnostics } from "../../proposal-outlook";
import { catalogDecision } from "../review-copy";
import type { TroubleshootingDetailsProps } from "./troubleshooting-details.type";

// How Loomarr handled the original suggestions, for someone working out why a title is or is
// not here.
const TroubleshootingDetails = ({
  proposal,
  assessment,
  assessmentPending,
  assessmentTimeZone,
}: TroubleshootingDetailsProps) => (
  <Stack borderColor="borderDecorative" borderTopWidth={1} paddingTop={12}>
    <Details fitSummary summary="Troubleshooting details" tone="secondary">
      <Stack gap="4" marginTop={12}>
        <Text as="p" textRole="hint" tone="secondary">
          This shows how Loomarr handled the original suggestions, before any changes you made.
        </Text>
        {proposal.rationale && (
          <Stack gap="1" render="section">
            <Text as="h3" textRole="cardLabel">
              Suggestion summary
            </Text>
            <Text as="p" textRole="compact" tone="secondary">
              {friendlyProposalRationale(proposal.rationale)}
            </Text>
          </Stack>
        )}
        {assessment && !assessmentPending && (
          <ProposalOutlookDiagnostics assessment={assessment} timeZone={assessmentTimeZone} />
        )}
        {proposal.trace?.candidates?.length ? (
          <Stack aria-label="Titles considered" gap="3" render="section">
            <Stack gap="2">
              <Text as="h3" textRole="cardLabel">
                Titles considered
              </Text>
              <Stack divided render="ul">
                {proposal.trace.candidates.map((candidate) => (
                  <Stack
                    key={`${candidate.key}-${candidate.disposition}-${candidate.reason}`}
                    paddingVertical={8}
                    render="li"
                  >
                    <Text as="p" textRole="cardLabel">
                      {friendlyCandidateName(candidate.name)}
                    </Text>
                    <Text as="p" textRole="compact" tone="secondary">
                      {catalogDecision(candidate.disposition, candidate.reason)}
                    </Text>
                  </Stack>
                ))}
              </Stack>
            </Stack>
            <Details fitSummary summary="Raw search data" textRole="hint">
              <Stack
                backgroundColor="surfaceElevated"
                borderRadius={6}
                margin={0}
                marginTop={8}
                maxHeight={288}
                padding={12}
                render="pre"
                style={{ overflow: "auto" }}
              >
                <Text as="span" textRole="mono" tone="primary">
                  {JSON.stringify(proposal.trace, null, 2)}
                </Text>
              </Stack>
            </Details>
          </Stack>
        ) : null}
      </Stack>
    </Details>
  </Stack>
);

export { TroubleshootingDetails };
