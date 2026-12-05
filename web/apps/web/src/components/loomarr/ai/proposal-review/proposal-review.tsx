import { provisionKey } from "@loomarr/core/provision";
import { Badge, type BadgeTone, Stack, Text } from "@loomarr/design-system";
import { useEffect, useRef, useState } from "react";
import {
  MAX_SUGGESTION_OPTIONS,
  selectedLineupContext,
  suggestionExpansionIntent,
  suggestionIdentity,
} from "@/components/loomarr/ai/suggestion-expansion";
import { ProposalEdit } from "../proposal-edit";
import { ProposalOutlook } from "../proposal-outlook";
import { ApprovalFooter } from "./approval-footer";
import { BriefCard } from "./brief-card";
import type { ProposalReviewProps, ProposalStatus } from "./proposal-review.type";
import { availabilitySummary } from "./review-copy";
import { ReviewExplanation } from "./review-explanation";
import { ReviewNotices } from "./review-notices";

const STATUS: Partial<Record<ProposalStatus, { label: string; tone: BadgeTone }>> = {
  submitted: { label: "Sent for approval", tone: "suggest" },
  approved: { label: "Created", tone: "lock" },
  denied: { label: "Not approved", tone: "onair" },
  superseded: { label: "Replaced", tone: "neutral" },
};

const ProposalReview = ({
  proposal,
  optionalSuggestions,
  expansionAdded,
  assessment,
  assessmentPending = false,
  assessmentTimeZone,
  edit,
  status = "draft",
  selfService = false,
  busy = false,
  revising = false,
  revisionError,
  showWorkflowHeading = true,
  onApprove,
  onDeny,
  onEdit,
  onRevise,
}: ProposalReviewProps) => {
  const actionable = status === "draft" || status === "submitted" || status === "partially-edited";
  const [findingMore, setFindingMore] = useState(false);
  const findingMoreStarted = useRef(false);
  const lineup = proposal.lineup ?? [];
  const acquisitions = proposal.acquisitions ?? [];
  const alternates = proposal.alternates ?? [];
  const suggestionIdentities = new Set(
    [...(optionalSuggestions ?? []), ...alternates].map(suggestionIdentity),
  );
  const dropped = new Set(edit?.drop ?? []);
  const selectedReady =
    lineup.filter((item) => !dropped.has(provisionKey(item))).length +
    (edit?.add?.filter((item) => item.inLibrary).length ?? 0);
  const selectedMissing =
    acquisitions.filter((item) => !dropped.has(provisionKey(item))).length +
    (edit?.add?.filter((item) => !item.inLibrary).length ?? 0);
  const selectedCount = selectedReady + selectedMissing;
  const currentLineup = selectedLineupContext(proposal, edit);
  const {
    refineText: _previousRefinement,
    currentLineup: _previousLineup,
    ...requestIntent
  } = proposal.intent;
  const statusDisplay = selfService ? (status === "approved" ? STATUS.approved : undefined) : STATUS[status];
  const scoresCurrent = status !== "partially-edited" && proposal.scores?.version === 1;
  const partialTheme = scoresCurrent && proposal.scores?.theme.status !== "supported";
  const controlsDisabled = busy || revising || findingMore;

  useEffect(() => {
    if (!findingMore) return;
    if (revising) findingMoreStarted.current = true;
    if (!revising && findingMoreStarted.current) {
      findingMoreStarted.current = false;
      setFindingMore(false);
    }
  }, [findingMore, revising]);

  return (
    <Stack gap="5" marginHorizontal="auto" maxWidth={768} paddingVertical={8} render="section" width="100%">
      <Stack align="start" direction="row" gap="control" justify="between" render="header" wrap>
        <Stack gap="1" minWidth={0}>
          {showWorkflowHeading ? (
            <>
              <Text as="h2" strong textRole="headline">
                Review your channel
              </Text>
              <Text as="p" textRole="cardLabel">
                {proposal.channelName || "Your new channel"}
              </Text>
            </>
          ) : (
            <Text as="h2" strong textRole="headline">
              {proposal.channelName || "Your new channel"}
            </Text>
          )}
        </Stack>
        {statusDisplay && (
          <Badge shape="square" tone={statusDisplay.tone}>
            {statusDisplay.label}
          </Badge>
        )}
      </Stack>

      <BriefCard
        intent={proposal.intent}
        canEdit={actionable && Boolean(onRevise)}
        disabled={controlsDisabled}
        onSubmit={
          onRevise ? (description) => onRevise({ ...requestIntent, description, currentLineup }) : undefined
        }
      />

      <Stack gap="1">
        <Text as="p" textRole="compact">
          {availabilitySummary(selectedCount, selectedReady, selectedMissing)}
        </Text>
        <ProposalOutlook assessment={assessment} pending={assessmentPending} showDetails={false} />
      </Stack>

      <ReviewNotices
        revising={revising}
        findingMore={findingMore}
        revisionError={revisionError}
        expansionAdded={expansionAdded}
        partialTheme={partialTheme}
      />

      <ProposalEdit
        lineup={lineup}
        acquisitions={acquisitions}
        alternates={alternates}
        optionalSuggestions={optionalSuggestions}
        onFindMore={
          actionable && onRevise && suggestionIdentities.size < MAX_SUGGESTION_OPTIONS
            ? () => {
                setFindingMore(true);
                onRevise(
                  suggestionExpansionIntent(proposal, edit, [...(optionalSuggestions ?? []), ...alternates]),
                );
              }
            : undefined
        }
        findingMore={findingMore}
        value={edit}
        onChange={onEdit}
        disabled={controlsDisabled}
      />

      <ApprovalFooter
        actionable={actionable}
        selectedCount={selectedCount}
        selectedMissing={selectedMissing}
        selfService={selfService}
        disabled={controlsDisabled}
        onApprove={onApprove}
        onDeny={onDeny}
      />

      <ReviewExplanation
        proposal={proposal}
        status={status}
        assessment={assessment}
        assessmentPending={assessmentPending}
        assessmentTimeZone={assessmentTimeZone}
      />
    </Stack>
  );
};

export { ProposalReview };
