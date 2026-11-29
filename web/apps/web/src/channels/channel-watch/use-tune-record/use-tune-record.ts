import { useEffect, useRef, useState } from "react";
import type { WatchPlayer } from "../../use-watch-player";

// What a settled tune leaves behind: whether the player holds a picture, and the recents record.
const useTuneRecord = (
  status: WatchPlayer["status"],
  channelId: string,
  onTuneSettled: ((channelId: string) => void) | undefined,
) => {
  // Once any channel has played here, a switch leaves its last frame held in the <video> while the
  // next one loads (VideoPlayer's held poster), and the tuner's wash drains it. ChannelWatch stays
  // mounted across a switch, so this outlives the channel prop. Before the first frame (a cold start)
  // there is nothing under the loader to drain.
  const [heldFrame, setHeldFrame] = useState(false);
  useEffect(() => {
    if (status === "playing") setHeldFrame(true);
  }, [status]);

  // Recents record a tune once it settles, never a warm or a channel surfed past (the API's rule):
  // once per channel, on its first frame.
  const settledRef = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (status !== "playing" || settledRef.current === channelId) return;
    settledRef.current = channelId;
    onTuneSettled?.(channelId);
  }, [status, channelId, onTuneSettled]);

  return heldFrame;
};

export { useTuneRecord };
