import { Action, Surface } from "@loomarr/design-system";

import {
  detailsWaiting,
  folderName,
  heldNames,
  heldTitle,
  skippedCallouts,
  unreadableNames,
  unreadableTitle,
} from "../../library-words";
import { usePhoneDensity } from "../../phone-density";
import { Callout } from "../callout";
import { CheckAgain } from "../check-again";
import { Headline } from "../headline";
import { KeepingUp } from "../keeping-up";
import type { LibrarySettingsProps } from "../library-settings.type";
import { ScanActions } from "../scan-actions";

// What the channels waiting for their files need (#3357). It stays true for the minutes between the
// files being found and the channels starting.
const filesWaiting = (health: LibrarySettingsProps["health"], addingFiles: boolean) => {
  if (addingFiles) return "There's nothing to play until Loomarr has added what's in your folders.";
  if (health === "folder_offline") {
    return "Their files may be in the folder Loomarr can't reach. The channels start a few minutes after the files are found.";
  }
  return "Loomarr hasn't found the downloaded files yet. If their folder isn't in use below, add it. The channels start a few minutes after the files are found.";
};

const LibraryStatus = ({
  health,
  folders,
  scan,
  readySoFar,
  held,
  unreadable = [],
  skipped = [],
  hooks,
  details,
  needsYou = 0,
  channelsOff = 0,
  checking,
  onCheckAgain,
  onRescan,
  onRefreshEverything,
  onConfirmRemoval,
  timeZone,
}: Pick<
  LibrarySettingsProps,
  | "health"
  | "folders"
  | "scan"
  | "readySoFar"
  | "held"
  | "unreadable"
  | "skipped"
  | "hooks"
  | "details"
  | "needsYou"
  | "channelsOff"
  | "checking"
  | "onCheckAgain"
  | "onRescan"
  | "onRefreshEverything"
  | "onConfirmRemoval"
  | "timeZone"
>) => {
  const density = usePhoneDensity();
  const inUse = folders.filter((f) => f.inUse);
  const offline = inUse.filter((f) => !f.readable);
  // What needs the maintainer leads. An import still running for the other folders keeps its bar,
  // step, file and time left below it; "All caught up" is never said beside something that isn't.
  // An empty folder is said on its own card; here it only keeps "All caught up" from being said.
  const skippedKinds = skippedCallouts(skipped);
  const alerted =
    (health !== "ok" && health !== "folder_empty") ||
    held.length > 0 ||
    unreadable.length > 0 ||
    skippedKinds.length > 0 ||
    channelsOff > 0;
  const importing = health !== "needs_folders" && scan.step !== "idle";
  // Looking up details comes after every file is in, so it adds none a channel could be waiting for.
  const addingFiles = importing && scan.step !== "lookingUp";
  // Titles stuck waiting for details are said under Keeping up to date, and keep "All caught up"
  // from being said too.
  const waiting = detailsWaiting(details, scan, timeZone);
  return (
    <Surface aria-label="Library status" gap="section" padding="section" role="region">
      {alerted ? null : (
        <Headline
          notAllThere={health === "folder_empty" || waiting !== undefined || needsYou > 0}
          readySoFar={readySoFar}
          scan={scan}
        />
      )}
      {channelsOff > 0 ? (
        // While files are still being added, the channels need nothing but time (#3357).
        <Callout
          actions={
            importing || health === "needs_folders" || health === "folder_offline" ? undefined : (
              <Action density={density} onPress={onRescan} tone="primary">
                Check files again
              </Action>
            )
          }
          title={
            channelsOff === 1
              ? "1 channel is waiting for its files"
              : `${channelsOff} channels are waiting for their files`
          }
        >
          {filesWaiting(health, addingFiles)}
        </Callout>
      ) : null}
      {held.map((removal) => (
        <Callout
          actions={
            <>
              <Action density={density} onPress={onRescan} tone="primary">
                Check files again
              </Action>
              <Action density={density} onPress={() => onConfirmRemoval(removal.path)} tone="danger">
                They're gone, remove them
              </Action>
            </>
          }
          key={removal.path}
          title={heldTitle(removal)}
        >
          {[heldNames(removal), "We haven't removed anything. If a drive is unplugged, plug it back in."]
            .filter(Boolean)
            .join(" ")}
        </Callout>
      ))}
      {unreadable.length > 0 ? (
        <Callout
          actions={
            <Action density={density} onPress={onRescan} tone="primary">
              Check files again
            </Action>
          }
          title={unreadableTitle(unreadable)}
        >
          {unreadableNames(unreadable)}
        </Callout>
      ) : null}
      {skippedKinds.map((kind) => (
        <Callout
          actions={
            <Action density={density} onPress={onRescan} tone="primary">
              Check files again
            </Action>
          }
          key={kind.key}
          title={kind.title}
        >
          {kind.body}
        </Callout>
      ))}
      {health === "folder_offline"
        ? offline.map((folder) => (
            <Callout
              actions={<CheckAgain checking={checking} onPress={onCheckAgain} />}
              key={folder.path}
              title={`Can't reach your ${folderName(folder.path)} folder`}
            >
              Nothing has been removed.
            </Callout>
          ))
        : null}
      {health === "needs_folders" ? (
        <Callout title="Tell Loomarr where your media is">
          {folders.length > 0
            ? "Loomarr found these folders. Choose the ones that hold your library and it will start adding your media."
            : "Loomarr didn't find any folders yet. Add the folder that holds your shows and movies."}
        </Callout>
      ) : null}
      {alerted && importing ? <Headline readySoFar={readySoFar} scan={scan} /> : null}
      {health === "needs_folders" ? null : <KeepingUp hooks={hooks} offline={offline} waiting={waiting} />}
      {health === "needs_folders" ? null : (
        <ScanActions onRefreshEverything={onRefreshEverything} onRescan={onRescan} scan={scan} />
      )}
    </Surface>
  );
};

export { LibraryStatus };
