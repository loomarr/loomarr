import { formatGuideTime } from "@loomarr/core/guide";
import { PlayerChrome, PlayerDetailsPanel, PlayerVolume } from "@loomarr/ui/watching";
import type { WatchChromeProps } from "./watch-chrome.type";

// WatchChrome — the §9 player chrome over the picture, fed from what ChannelWatch holds.
const WatchChrome = ({
  captions,
  chrome,
  chromeData,
  detailRows,
  detailsOpen,
  hasAirings,
  ident,
  inMenu,
  last,
  onCloseDetails,
  onCopyDetails,
  onLeave,
  onPhone,
  onToggleVolume,
  opened,
  player,
  readout,
  sheet,
  signature,
  startedMuted,
  subtitlesOn,
  surf,
  toggleSheet,
  touch,
  viewerTimeMs,
  volumeOpen,
  volumeShown,
  watermark,
}: WatchChromeProps) => {
  const density = touch ? "touch" : "pointer";
  return (
    <PlayerChrome
      band={chromeData.band}
      captions={captions}
      density={density}
      formatTime={formatGuideTime}
      ident={ident}
      layout={onPhone ? "portrait" : "overlay"}
      keys={{
        density,
        // Last is a key everywhere (§9.7); a phone's More has no row for it.
        last,
        moreOpen: sheet === "more",
        onChannelDown: player.canSurf ? () => player.step(-1) : undefined,
        onChannelUp: player.canSurf ? () => player.step(1) : undefined,
        onMore: () => toggleSheet("more"),
        onTogglePlay: chrome.toggle,
        playing: chrome.playing,
        pointer: !touch,
        // Volume is desktop's: a phone's own buttons set it.
        volume: touch ? undefined : { muted: chrome.muted, onPress: onToggleVolume, open: volumeOpen },
      }}
      live={player.liveTransport.state}
      menu={
        volumeShown ? (
          <PlayerVolume
            muted={chrome.muted}
            onVolume={(level) => {
              chrome.setVolume(level);
              chrome.setMuted(level === 0);
            }}
            volume={chrome.volume}
          />
        ) : inMenu ? (
          opened
        ) : undefined
      }
      onGoLive={chrome.goLive}
      readout={readout}
      {...(surf ? { surf } : {})}
      panel={
        detailsOpen && !touch ? (
          <PlayerDetailsPanel
            density={density}
            onClose={onCloseDetails}
            onCopy={onCopyDetails}
            rows={detailRows}
          />
        ) : undefined
      }
      onLeave={onLeave}
      // The film strip is the band's foot on a pointer device (§9.2); a phone's is in More.
      schedule={
        !touch && hasAirings
          ? {
              info: sheet === "info",
              onSeek: chrome.seekTo,
              playheadMs: viewerTimeMs,
              segments: chromeData.segments,
              window: chromeData.window,
            }
          : undefined
      }
      sheet={inMenu ? undefined : opened}
      utilities={{
        audioOpen: sheet === "audio",
        density,
        fullscreen: chrome.fullscreen,
        onAudio: () => toggleSheet("audio"),
        onFullscreen: chrome.toggleFullscreen,
        onSubtitles: () => toggleSheet("subtitles"),
        pointer: !touch,
        subtitlesOn,
        subtitlesOpen: sheet === "subtitles",
      }}
      unmute={startedMuted && chrome.muted ? () => chrome.setMuted(false) : undefined}
      // The quiet flip keeps the band up (§9.4); only the full signature hides it.
      visible={onPhone || (chrome.controlsShown && !signature)}
      watermark={onPhone ? undefined : watermark}
    />
  );
};

export { WatchChrome };
