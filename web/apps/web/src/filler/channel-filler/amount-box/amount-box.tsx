import { Field, Surface } from "@loomarr/design-system";
import type { ComponentProps } from "react";

// The custom number beside its unit words, sized for a few digits.
const AmountBox = (props: ComponentProps<typeof Field>) => (
  <Surface backgroundColor="transparent" borderWidth={0} width={96}>
    <Field autoCorrect={false} {...props} />
  </Surface>
);

export { AmountBox };
