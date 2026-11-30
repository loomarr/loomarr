import { GridItem, Stack, Text } from "@loomarr/design-system";
import { FieldHelp } from "../../../feedback";
import { PolicyFieldSource } from "../../policy-field-source";
import type { PolicyFieldProps } from "./policy-field.type";

// PolicyField — one defaultable field (#1817 item 4): its label and (i) help on the left, where
// the value comes from and a Reset on the right, the control below. The (i) icon replaces the
// old permanent helper `<p>` under every control, so the guidance is on hover, not always on
// screen. `htmlFor` ties the label to a single control; a field with several inputs leaves it
// out and labels its group by `labelId` instead.
const PolicyField = ({ id, htmlFor, label, help, overridden, onReset, wide, children }: PolicyFieldProps) => {
  const labelId = `${id}-label`;
  return (
    <GridItem span={wide ? { base: 1, sm: "full" } : 1}>
      <Stack gap="1.5">
        <Stack align="center" direction="row" gap="inline" justify="between" wrap>
          <Stack align="center" direction="row" gap="1.5">
            <Text as="label" htmlFor={htmlFor} id={labelId} textRole="label">
              {label}
            </Text>
            <FieldHelp label={label}>{help}</FieldHelp>
          </Stack>
          <PolicyFieldSource overridden={overridden} onReset={onReset} label={label} />
        </Stack>
        {children}
      </Stack>
    </GridItem>
  );
};

export { PolicyField };
