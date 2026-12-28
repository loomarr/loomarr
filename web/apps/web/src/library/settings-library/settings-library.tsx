import * as libraryApi from "@loomarr/api/endpoints/library";
import { LibrarySettings } from "@loomarr/ui";
import { ErrorState } from "@/components/loomarr/feedback/error-state";
import { useHouseholdTimeZone } from "@/lib/use-household-time-zone";
import { readyTitleOf } from "../ready-title";
import { useFolderBrowser } from "../use-folder-browser";
import { useLibraryFolders } from "../use-library-folders";

// Settings → Library's media folders (#2151 decisions 6 and 29). The server discovers folders from
// the media server, Sonarr and Radarr and checks each one; this page shows them and records the
// maintainer's choices, the path map, rescans and confirmed removals.

const SettingsLibrary = () => {
  const folders = useLibraryFolders();
  const folderBrowser = useFolderBrowser();
  const timeZone = useHouseholdTimeZone();
  const mutation = { mutation: { onSettled: folders.refresh } };
  const map = libraryApi.useSetLibraryPathMapping(mutation);
  const rescan = libraryApi.useRescanLibrary(mutation);
  const refresh = libraryApi.useRefreshLibrary(mutation);
  const confirmRemoval = libraryApi.useConfirmLibraryRemoval(mutation);

  const body = folders.roots;
  const current = folders.status;
  const health = current?.health;

  const error = folders.error ?? map.error ?? rescan.error ?? refresh.error ?? confirmRemoval.error;
  // The route's loader ensured the folders and the status, and its error view takes a first read
  // that fails, so the page always opens on them. A failed refresh or action shows above them.
  if (!body || !current || !health) return null;

  return (
    <>
      {error ? <ErrorState error={error} /> : null}
      <LibrarySettings
        channelsOff={current.channelsOff}
        checking={folders.checking}
        folders={body.roots}
        health={health}
        held={current.held}
        unreadable={current.unreadable}
        skipped={current.skipped}
        hooks={current.hooks}
        details={current.details}
        needsYou={current.needsYou}
        scan={current.scan}
        readySoFar={folders.readySoFar.map(readyTitleOf)}
        onRescan={() => rescan.mutate()}
        onRefreshEverything={() => refresh.mutate()}
        onConfirmRemoval={(path) => confirmRemoval.mutate({ data: { path } })}
        onAddFolder={folders.onAddFolder}
        folderBrowser={folderBrowser}
        onCheckAgain={folders.onCheckAgain}
        onMapFolder={(row) => map.mutate({ data: row })}
        onUseFolder={folders.onUseFolder}
        pathMap={body.pathMap}
        timeZone={timeZone}
      />
    </>
  );
};

export { SettingsLibrary };
