import { Action, breakpoints, Field, Stack, Text, useWindowWidth } from "@loomarr/design-system";
import { useId, useState } from "react";
import { useAppForm } from "@/lib/app-form";
import type { ApprovalFooterProps } from "./approval-footer.type";

// Create or turn down. It stays mounted while it shows nothing, so a half-written denial
// reason is still there when the draft becomes actionable again.
const ApprovalFooter = ({
  actionable,
  selectedCount,
  selectedMissing,
  selfService,
  disabled,
  onApprove,
  onDeny,
}: ApprovalFooterProps) => {
  const [denying, setDenying] = useState(false);
  const reasonId = useId();
  // Below `sm` the approval footer floats over the title list; from `sm` up it sits in the flow.
  const floatingFooter = useWindowWidth() < breakpoints.sm;
  // Why an admin turns the request down: optional, and the requester sees it.
  const denyForm = useAppForm({
    defaultValues: { reason: "" },
    onSubmit: ({ value }) => onDeny?.(value.reason.trim() || undefined),
  });

  if (!actionable || !onApprove) return null;

  return (
    <Stack
      backgroundColor={floatingFooter ? "surfaceRaised" : undefined}
      borderColor="borderDecorative"
      borderTopWidth={1}
      gap="control"
      marginHorizontal={floatingFooter ? -16 : 0}
      paddingBottom={floatingFooter ? 16 : 0}
      paddingHorizontal={floatingFooter ? 16 : 0}
      paddingTop={16}
      render="footer"
      style={floatingFooter ? { bottom: 0, position: "sticky", zIndex: 10 } : undefined}
    >
      <div>
        <Text as="p" textRole="cardLabel">
          {selectedCount === 0
            ? "Choose at least one title"
            : selectedMissing > 0
              ? `Loomarr will add ${selectedMissing} missing ${selectedMissing === 1 ? "title" : "titles"}.`
              : "Everything selected is already in your library."}
        </Text>
      </div>

      {denying && !selfService ? (
        <Stack gap="inline">
          <denyForm.Field name="reason">
            {(field) => (
              <Field
                autoFocus
                disabled={disabled}
                id={reasonId}
                label="Why not? Optional: the requester sees this."
                onChangeText={field.handleChange}
                placeholder="For example, ask for fewer new titles"
                value={field.state.value}
              />
            )}
          </denyForm.Field>
          <Stack direction="row" gap="inline" justify="end" wrap>
            <Action disabled={disabled} onPress={() => setDenying(false)} variant="ghost">
              Cancel
            </Action>
            <Action
              disabled={disabled}
              icon="close"
              onPress={() => void denyForm.handleSubmit()}
              variant="outline"
            >
              Not approved
            </Action>
          </Stack>
        </Stack>
      ) : (
        <Stack direction="row" gap="inline" justify="end" wrap>
          {onDeny && (
            <Action
              disabled={disabled}
              onPress={() => (selfService ? onDeny() : setDenying(true))}
              variant="ghost"
            >
              {selfService ? "Discard" : "Not approved"}
            </Action>
          )}
          <Action disabled={disabled || selectedCount === 0} icon="success" onPress={onApprove}>
            Create channel
          </Action>
        </Stack>
      )}
    </Stack>
  );
};

export { ApprovalFooter };
