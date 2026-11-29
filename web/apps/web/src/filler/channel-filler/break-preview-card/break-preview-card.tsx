import { pluralize } from "@loomarr/core/format";
import { Card, Stack, Text, TextLink } from "@loomarr/design-system";
import { Link } from "@tanstack/react-router";
import { PodTimeline } from "@/components/loomarr/filler/pod-timeline";
import type { BreakPreviewCardProps } from "./break-preview-card.type";

// The live break — the ground-truth preview of the current draft.
const BreakPreviewCard = ({ preview, isPreviewing, hasError, onPreviewClip }: BreakPreviewCardProps) => {
  const entries = preview?.entries ?? [];

  return (
    <Card gap={8} padding={20} render="section">
      <Text as="h3" textRole="heading">
        Preview break
      </Text>
      {hasError ? (
        <Text as="p" textRole="compact" tone="danger">
          Couldn't assemble a preview for this selection. Adjust the criteria and try again.
        </Text>
      ) : entries.length === 0 ? (
        <Text as="p" textRole="compact" tone="secondary">
          {isPreviewing ? (
            "Assembling preview…"
          ) : (
            <>
              No clips match these choices yet. Breaks use the bumper card for now. Adjust the choices above,
              or{" "}
              <TextLink render={<Link to="/filler/library" />} tone="primary" underline="hover">
                browse your filler library
              </TextLink>
              .
            </>
          )}
        </Text>
      ) : (
        <Stack opacity={isPreviewing ? 0.6 : 1} style={{ transition: "opacity 150ms" }}>
          <PodTimeline entries={entries} matchLevel={preview?.matchLevel} onPreview={onPreviewClip} />
          <Stack marginTop={8}>
            <Text as="p" textRole="compact" tone="secondary">
              {`A sample break of ${pluralize(entries.length, "clip")}, put together the way this channel does it. Click a clip to play it.`}
            </Text>
          </Stack>
        </Stack>
      )}
    </Card>
  );
};

export { BreakPreviewCard };
