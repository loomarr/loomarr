import { Stack, Text } from "@loomarr/design-system";
import type { WhyTheseTitlesProps } from "./why-these-titles.type";

const WhyTheseTitles = ({ proposal, status }: WhyTheseTitlesProps) => (
  <Stack aria-label="Why these titles" gap="inline" render="section">
    <Text as="h3" textRole="cardLabel">
      Why these titles
    </Text>
    {status === "partially-edited" ? (
      <Text as="p" textRole="compact" tone="secondary">
        You changed the title list. Check any titles you added against your brief.
      </Text>
    ) : proposal.manual ? (
      <Text as="p" textRole="compact" tone="secondary">
        You picked every title in this channel yourself — there's nothing to check.
      </Text>
    ) : proposal.scores?.version !== 1 ? (
      <Text as="p" textRole="compact" tone="secondary">
        Loomarr couldn't check this saved draft. Review each title before creating the channel.
      </Text>
    ) : (
      <>
        <Text as="p" textRole="compact" tone="secondary">
          {proposal.scores.theme.basis === "named_membership"
            ? "These suggestions are listed as part of the lineup you asked for."
            : proposal.scores.theme.basis === "none"
              ? "Review the titles to decide whether this is the channel you want."
              : "We compared the titles with your description. Remove anything that doesn't fit."}
        </Text>
        {proposal.scores.theme.basis === "qualifiers" && (
          <ul style={{ listStyle: "disc inside", margin: 0, padding: 0 }}>
            {(proposal.scores.theme.qualifiers ?? []).map((qualifier) => (
              <Text as="li" key={qualifier.term} textRole="compact" tone="secondary">
                “{qualifier.term}” fits {qualifier.supportedItems} of {proposal.scores?.theme.assessedItems}{" "}
                titles Loomarr could check
              </Text>
            ))}
          </ul>
        )}
        {proposal.scores.era.status !== "not_requested" && (
          <Text as="p" textRole="compact" tone="secondary">
            {proposal.scores.era.status === "unassessed"
              ? "Loomarr could not check the date range because some release or air dates were missing."
              : `${proposal.scores.era.matchingItems} of ${proposal.scores.era.assessedItems} titles with known dates matched your requested range.`}
          </Text>
        )}
      </>
    )}
  </Stack>
);

export { WhyTheseTitles };
