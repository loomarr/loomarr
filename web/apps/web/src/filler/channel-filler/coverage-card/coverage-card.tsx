import { Card, Text } from "@loomarr/design-system";
import { CoverageMeter } from "@/components/loomarr/filler/coverage-meter";
import { poolSummary } from "../pool-summary";
import type { CoverageCardProps } from "./coverage-card.type";

// Saved truth comes before authoring. An operator should see whether this channel already
// works before meeting the controls that can make its pool narrower. This is intentionally
// not collapsed: coverage is the primary answer, not advanced diagnosis. The headings and
// sentences on this page are the web mock's.
const CoverageCard = ({ coverage, placeLabel, isLoading, hasError }: CoverageCardProps) => (
  <Card gap={12} padding={20} render="section">
    <div>
      <Text as="h3" textRole="heading">
        What this channel can play
      </Text>
      <Text as="p" textRole="compact" tone="secondary">
        {poolSummary(coverage, placeLabel) ?? "Clips that fit this channel's settings right now."}
      </Text>
    </div>
    {isLoading ? (
      <Text as="p" textRole="compact" tone="secondary">
        Checking saved coverage…
      </Text>
    ) : hasError ? (
      <Text as="p" textRole="compact" tone="danger">
        Saved coverage could not be checked. Your existing channel settings are unchanged.
      </Text>
    ) : coverage ? (
      <CoverageMeter coverage={coverage} />
    ) : (
      <Text as="p" textRole="compact" tone="secondary">
        Coverage becomes available after filler is configured for this install.
      </Text>
    )}
  </Card>
);

export { CoverageCard };
