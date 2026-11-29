import { Action, Stack, Text } from "@loomarr/design-system";
import type { StoredSecretProps } from "./stored-secret.type";

// A stored secret: its masked tail, never the value, with the way to replace it.
const StoredSecret = ({ preview, onReplace }: StoredSecretProps) => (
  <Stack align="center" direction="row" gap="inline">
    <Stack
      align="center"
      borderColor="$borderControl"
      borderRadius={6}
      borderWidth={1}
      direction="row"
      flexBasis="0%"
      flexGrow={1}
      height={36}
      paddingHorizontal={12}
      render="span"
    >
      <Text as="span" textRole="mono" tone="secondary">
        {preview ?? "stored"}
      </Text>
    </Stack>
    <Action onPress={onReplace} variant="outline">
      Replace
    </Action>
  </Stack>
);

export { StoredSecret };
