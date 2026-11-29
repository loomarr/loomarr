import { Card, Text } from "@loomarr/design-system";
import type { ReviewNoticesProps } from "./review-notices.type";

// What is happening to the suggestions right now. A fragment, so each notice is a child of the
// page's stack and takes its gap.
const ReviewNotices = ({
  revising,
  findingMore,
  revisionError,
  expansionAdded,
  partialTheme,
}: ReviewNoticesProps) => (
  <>
    {(revising || findingMore) && (
      <div role="status">
        <Text as="p" textRole="compact" tone="secondary">
          {findingMore
            ? "Finding more suggestions… Your selected titles won’t change."
            : "Updating suggestions… Your current lineup will stay here until the new one is ready."}
        </Text>
      </div>
    )}

    {revisionError && !revising && !findingMore && (
      <Card borderRadius={6} paddingHorizontal={12} paddingVertical={8} role="alert" tone="onair">
        <Text as="p" textRole="compact">
          We couldn't update the suggestions. Your current lineup is unchanged.
        </Text>
      </Card>
    )}

    {expansionAdded === 0 && !revising && !findingMore && !revisionError && (
      <div role="status">
        <Text as="p" textRole="compact" tone="secondary">
          Loomarr didn’t find any new strong matches this time. Your existing options are still here.
        </Text>
      </div>
    )}

    {partialTheme && (
      <div role="status">
        <Text as="p" textRole="compact" tone="warning">
          <Text as="span" textRole="cardLabel" tone="warning">
            Some titles may be a loose match.
          </Text>{" "}
          Remove anything that does not fit, or edit the brief.
        </Text>
      </div>
    )}
  </>
);

export { ReviewNotices };
