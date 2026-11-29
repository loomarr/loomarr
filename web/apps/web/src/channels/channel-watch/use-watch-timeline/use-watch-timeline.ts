import * as channelsApi from "@loomarr/api/endpoints/channels";
import { unwrap } from "@loomarr/api/unwrap";
import { useEffect } from "react";
import { untilNowEnds } from "../until-now-ends";

// The chrome's data: the channel's schedule strip (programmes and the breaks between them, each with
// its stills and every spot in a break). A schedule change reads it again on the channel's frame;
// time alone changes it as the airing on now ends, so it is read again then (#3352).
const useWatchTimeline = (channelId: string, paused: boolean) => {
  const timeline = channelsApi.useChannelTimeline(channelId, undefined, {
    query: { enabled: !paused, retry: false },
  });
  const timelineBody = unwrap(timeline.data);
  const airings = timelineBody?.airings ?? [];
  const serverAtProjection = timelineBody?.serverNowMs;
  // The server's clock, projected forward since the read.
  const serverNowMs =
    serverAtProjection === undefined
      ? undefined
      : serverAtProjection + Math.max(0, Date.now() - timeline.dataUpdatedAt);
  const nowEndsInMs = untilNowEnds(airings, serverAtProjection);
  const { refetch } = timeline;
  useEffect(() => {
    if (paused || nowEndsInMs === undefined) return;
    const timer = setTimeout(() => void refetch(), nowEndsInMs);
    return () => clearTimeout(timer);
  }, [paused, nowEndsInMs, refetch]);

  return { airings, serverNowMs };
};

export { useWatchTimeline };
