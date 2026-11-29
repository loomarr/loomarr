import type { ChannelDTO } from "@loomarr/api/models/channelDTO";
import { playbarFromTimeline } from "@loomarr/ui/watching";

type Timeline = Parameters<typeof playbarFromTimeline>[0];

// The lower third and the playbar, read from the timeline the way every client reads it (§9). The
// live edge is the server's clock, projected forward since the read; until the first read it is this
// machine's.
const watchPlaybar = (
  channel: ChannelDTO,
  airings: Timeline["airings"],
  live: Timeline["live"],
  serverNowMs: number | undefined,
  playheadMs: Timeline["playheadMs"],
) => {
  const filler = channel.policy?.filler;
  return playbarFromTimeline({
    airings,
    channel: {
      ...(channel.decade === undefined ? {} : { decade: channel.decade }),
      era: filler?.era,
      name: channel.name,
      number: String(channel.number),
      place: filler?.geography?.place,
    },
    live,
    nowMs: serverNowMs ?? Date.now(),
    playheadMs,
  });
};

export { watchPlaybar };
