import { FieldHint, GridItem, Icon, icons, Stack } from "@loomarr/design-system";
import type { FieldNotesProps } from "./field-notes.type";

// The lines under a setting's control: its summary, a reset-value caution, and why it is
// unavailable.
const FieldNotes = ({ id, doc, caution, disabledReason }: FieldNotesProps) => (
  <>
    {/* The summary: one sentence, always visible, and the control's description. */}
    {doc && (
      <GridItem span="full">
        <FieldHint id={`${id}-doc`}>{doc}</FieldHint>
      </GridItem>
    )}

    {caution && (
      <GridItem span="full">
        <FieldHint tone="error">
          <Stack align="center" direction="row" gap="1" render="span">
            <Icon decorative glyph={icons.alert} size="compact" tone="inherit" />
            The stored value was invalid and has been reset to the default.
          </Stack>
        </FieldHint>
      </GridItem>
    )}

    {disabledReason && (
      <GridItem span="full">
        <FieldHint id={`${id}-unavailable`} role="alert" tone="error">
          <Stack align="start" direction="row" gap="1" render="span">
            <Stack direction="row" marginTop={2} render="span">
              <Icon decorative glyph={icons.alert} size="compact" tone="inherit" />
            </Stack>
            {disabledReason}
          </Stack>
        </FieldHint>
      </GridItem>
    )}
  </>
);

export { FieldNotes };
