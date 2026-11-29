import { Stack, Text } from "@loomarr/design-system";
import type { WithUnitProps } from "./with-unit.type";

// A number box with its unit beside it: the bytes editor's MiB, or a registry-declared unit.
const WithUnit = ({ unit, children }: WithUnitProps) => (
  <Stack direction="row" gap="inline">
    {children}
    <Stack
      align="center"
      borderColor="$borderControl"
      borderRadius={6}
      borderWidth={1}
      flexShrink={0}
      height={40}
      justify="center"
      render="span"
      width={64}
    >
      <Text as="span" textRole="compact" tone="secondary">
        {unit}
      </Text>
    </Stack>
  </Stack>
);

export { WithUnit };
