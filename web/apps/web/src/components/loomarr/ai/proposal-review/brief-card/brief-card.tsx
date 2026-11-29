import { Action, Card, Details, Field, Grid, Stack, Text } from "@loomarr/design-system";
import { Fragment, useState } from "react";
import { useAppForm } from "@/lib/app-form";
import { requestDetails } from "../review-copy";
import type { BriefCardProps } from "./brief-card.type";

// The request as the draft's brief: quoted when settled, a form while it is being reworded.
const BriefCard = ({ intent, canEdit, disabled, onSubmit }: BriefCardProps) => {
  const [editingBrief, setEditingBrief] = useState(false);
  const briefForm = useAppForm({
    defaultValues: { brief: intent.description },
    onSubmit: ({ value }) => {
      const description = value.brief.trim();
      if (!description || !onSubmit) return;
      onSubmit(description);
      setEditingBrief(false);
    },
  });
  const details = requestDetails(intent);

  return editingBrief ? (
    <Card borderRadius={8} padding={16} tone="suggest">
      <Stack
        gap="3"
        onSubmit={(event) => {
          event.preventDefault();
          void briefForm.handleSubmit();
        }}
        render="form"
      >
        <briefForm.Field name="brief">
          {(field) => (
            <Field
              accessibilityLabel="Channel brief"
              description="Loomarr will refresh its suggestions. Your title choices stay with the draft."
              disabled={disabled}
              label="Update your brief"
              multiline
              numberOfLines={3}
              onChangeText={field.handleChange}
              value={field.state.value}
            />
          )}
        </briefForm.Field>
        {details.length > 0 && (
          <Details fitSummary summary={`Other request details (${details.length})`} tone="secondary">
            <Grid
              backgroundColor="washCanvas60"
              borderRadius={6}
              columnGap="4"
              columns={{ base: 1, sm: ["auto", "1fr"] }}
              marginTop={8}
              padding={12}
              render="dl"
              rowGap="1.5"
            >
              {details.map(([label, value]) => (
                <Fragment key={label}>
                  <Text as="dt" textRole="cardLabel" tone="secondary">
                    {label}
                  </Text>
                  <Text as="dd" textRole="compact">
                    {value}
                  </Text>
                </Fragment>
              ))}
            </Grid>
          </Details>
        )}
        <Stack direction="row" gap="inline" justify="end" wrap>
          <Action onPress={() => setEditingBrief(false)} variant="ghost">
            Cancel
          </Action>
          <briefForm.Subscribe selector={(state) => state.values.brief.trim() === ""}>
            {(empty) => (
              <Action disabled={disabled || empty} submit tone="suggest">
                Update suggestions
              </Action>
            )}
          </briefForm.Subscribe>
        </Stack>
      </Stack>
    </Card>
  ) : (
    <Stack
      align="start"
      borderBottomWidth={1}
      borderColor="borderDecorative"
      borderTopWidth={1}
      direction="row"
      gap="control"
      justify="between"
      paddingVertical={12}
      wrap
    >
      <Stack flexBasis="0%" flexGrow={1} minWidth={0}>
        <Text as="p" textRole="compact" tone="secondary">
          “{intent.description}”
        </Text>
      </Stack>
      {canEdit && (
        <Stack flexShrink={0} marginVertical={-4}>
          <Action
            disabled={disabled}
            onPress={() => {
              briefForm.reset({ brief: intent.description });
              setEditingBrief(true);
            }}
            variant="ghost"
          >
            Edit brief
          </Action>
        </Stack>
      )}
    </Stack>
  );
};

export { BriefCard };
