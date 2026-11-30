import type { PlayerChrome, PlayerDetailsPanel, playbarFromTimeline } from "@loomarr/ui/watching";
import type { ComponentProps, ReactNode } from "react";
import type { VideoPlayerChrome } from "@/components/loomarr/player/video-player";
import type { WatchPlayer } from "../../use-watch-player";
import type { useWatchShortcuts } from "../../use-watch-shortcuts";

type ChromeProps = ComponentProps<typeof PlayerChrome>;
type Shortcuts = ReturnType<typeof useWatchShortcuts>;

interface WatchChromeProps {
  /** The VideoPlayer's controls and state. */
  chrome: VideoPlayerChrome;
  chromeData: ReturnType<typeof playbarFromTimeline>;
  player: Pick<WatchPlayer, "canSurf" | "liveTransport" | "step">;
  captions: ChromeProps["captions"];
  ident: ChromeProps["ident"];
  readout: ChromeProps["readout"];
  surf: ChromeProps["surf"];
  watermark: ChromeProps["watermark"];
  /** A finger gets the touch form; a portrait phone also pins the picture. */
  touch: boolean;
  onPhone: boolean;
  /** The last channel's key, absent when there is none. */
  last: { number: string; onPress: () => void } | undefined;
  sheet: Shortcuts["sheet"];
  toggleSheet: Shortcuts["toggleSheet"];
  /** What the open menu or sheet draws. */
  opened: ReactNode;
  /** `opened` sits in the control cluster's menu rather than a sheet. */
  inMenu: boolean;
  volumeOpen: boolean;
  volumeShown: boolean;
  onToggleVolume: () => void;
  detailsOpen: boolean;
  detailRows: ComponentProps<typeof PlayerDetailsPanel>["rows"];
  onCloseDetails: () => void;
  onCopyDetails: (text: string) => void;
  onLeave: () => void;
  hasAirings: boolean;
  viewerTimeMs: number;
  subtitlesOn: boolean;
  startedMuted: boolean;
  /** The full tune signature is on screen, which hides the band. */
  signature: boolean;
}

export type { WatchChromeProps };
