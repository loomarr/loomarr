import { Action, Stack, Text } from "@loomarr/design-system";
import type { DraftApplyBarProps } from "./draft-apply-bar.type";

// Apply / Discard — offered only when the draft differs from what's saved. Apply is the
// seamless commit; Discard throws the draft away.
const DraftApplyBar = ({ isApplying, onApply, onDiscard }: DraftApplyBarProps) => (
  <Stack
    align="center"
    borderColor="borderDecorative"
    borderRadius={12}
    borderWidth={1}
    backgroundColor="surfaceElevated"
    direction="row"
    gap="inline"
    padding={12}
    style={{ bottom: 0, position: "sticky" }}
  >
    <Action disabled={isApplying} onPress={onApply} tone="suggest">
      {isApplying ? "Applying…" : "Apply filler"}
    </Action>
    <Action disabled={isApplying} onPress={onDiscard} variant="ghost">
      Discard
    </Action>
    <Text marginLeft="auto" textRole="hint" tone="secondary">
      Unsaved changes
    </Text>
  </Stack>
);

export { DraftApplyBar };
