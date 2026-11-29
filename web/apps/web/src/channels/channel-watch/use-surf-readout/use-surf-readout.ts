import type { ChannelDTO } from "@loomarr/api/models/channelDTO";
import { surfCardsFromGuide, useSurfCards } from "@loomarr/ui/watching";
import { useMemo } from "react";
import type { useNumberEntry } from "../../use-number-entry";
import type { WatchChannels } from "../../use-watch-channels";
import type { WatchPlayer } from "../../use-watch-player";

// The number readout, top right of the frame, drawn by the chrome (it keeps it clear of the
// watermark): the digits so far, dashed out to the longest channel number, over "Enter channel" or,
// for a number no channel has, "No such channel". On a solid ink backing (§9.2), white, never amber.
// Flipping (§9.2): each Channel key tunes at once, and the cards ride along in the band's place; the
// band is down, so the readout names the channel.
const useSurfReadout = (
  guide: WatchChannels["guide"],
  player: Pick<WatchPlayer, "catalog" | "flipKey">,
  channel: ChannelDTO,
  entry: Pick<ReturnType<typeof useNumberEntry>, "digits" | "missed" | "width">,
) => {
  const surfCards = useMemo(
    () => (guide ? surfCardsFromGuide(player.catalog, guide.layout, guide.nowMs) : []),
    [player.catalog, guide],
  );
  const surf = useSurfCards(surfCards, channel.id, player.flipKey);
  const readout = entry.digits
    ? { digits: entry.missed ? entry.digits : entry.digits.padEnd(entry.width, "–"), missed: entry.missed }
    : surf
      ? { digits: String(channel.number), name: channel.name, quiet: true }
      : undefined;
  return { readout, surf };
};

export { useSurfReadout };
