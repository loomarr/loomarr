import type { FillerStorageStatusDTO } from "@loomarr/api/models/fillerStorageStatusDTO";
import { SettingKey } from "@loomarr/api/models/settingKey";
import { formatBytes } from "@loomarr/core/format";
import { Action, Card, Stack, Surface, Text } from "@loomarr/design-system";

interface StorageSummaryProps {
  storage?: FillerStorageStatusDTO;
}

const storagePauseMessage = (pausedBy?: FillerStorageStatusDTO["pausedBy"]): string | undefined => {
  switch (pausedBy) {
    case "library_limit":
      return "New filler is paused because the library reached its allowance. Remove clips or increase it.";
    case "host_reserve":
      return "New filler is paused because this drive is running low. Free some space to continue.";
    case "capacity_unavailable":
      return "Loomarr cannot safely check this folder's available space. Check the drive or choose another folder.";
    case "estimate_unknown":
      return "A download could not be sized safely and was stopped. The folder is fine; Loomarr will try again.";
    default:
      return undefined;
  }
};

const StorageSummary = ({ storage }: StorageSummaryProps) => {
  if (!storage) {
    return (
      <Card paddingHorizontal={16} paddingVertical={12}>
        <Text as="p" aria-live="polite" textRole="compact" tone="secondary">
          Checking this drive…
        </Text>
      </Card>
    );
  }
  const pauseMessage = storagePauseMessage(storage.pausedBy);
  // The server owns the warning threshold (storage state); a nearly full or full allowance offers
  // the way out (#2737), which is the allowance field just above.
  const allowanceFull = storage.state === "approaching" || storage.pausedBy === "library_limit";
  const body = (
    <>
      <Text as="p" textRole="cardLabel">
        {storage.automatic ? "Automatic" : "Custom"} {formatBytes(storage.softBudgetBytes)} allowance
      </Text>
      <Stack marginTop={4}>
        <Text as="p" textRole="body" tone={allowanceFull ? "warning" : "muted"}>
          {formatBytes(storage.managedBytes)} used · {formatBytes(storage.availableBytes)} available to
          Loomarr. Loomarr keeps at least {formatBytes(storage.hardReserveBytes)} free for this device.
        </Text>
      </Stack>
      {pauseMessage ? (
        <Stack marginTop={8}>
          <Text as="p" textRole="compact" tone="warning">
            {pauseMessage}
          </Text>
        </Stack>
      ) : null}
      {allowanceFull ? (
        <Surface alignItems="flex-start" backgroundColor="transparent" borderWidth={0} marginTop={12}>
          <Action
            variant="outline"
            onPress={() =>
              document.getElementById(`setting-${SettingKey.FillerStorageLibraryBudgetGb}`)?.focus()
            }
          >
            Raise allowance
          </Action>
        </Surface>
      ) : null}
    </>
  );
  // A full or paused allowance is a caution: the DS caution frame. Otherwise it is the quiet strip.
  return pauseMessage || allowanceFull ? (
    <Card borderRadius={8} paddingHorizontal={16} paddingVertical={12} role="status" tone="caution">
      {body}
    </Card>
  ) : (
    <Card paddingHorizontal={16} paddingVertical={12} role="status">
      {body}
    </Card>
  );
};

export type { StorageSummaryProps };
export { StorageSummary };
