import * as channelsApi from "@loomarr/api/endpoints/channels";
import { useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { guideWindow } from "../../guide-window";
import { FORWARD_DAYS } from "../guide-page-model";

interface NeighbourPrefetch {
  // False while the shown window is still loading, and on the Now/Next list.
  enabled: boolean;
  anchorMs: number;
  dayOffset: number;
  hourShift: number;
  windowMinutes: number;
  startHour: number | null;
  timeZone: string | undefined;
}

// Warm the windows one click away — an hour either side (the stepper) and tomorrow at the same
// offset (the day picker's next stop) — once the CURRENT one has really loaded. Not while the
// displayed data is still the previous window's placeholder, or a click would fan out requests
// for windows the operator has already left. `prefetchQuery` honours the client's staleTime, so
// settling on the same window twice does not refetch.
const useNeighbourPrefetch = ({
  enabled,
  anchorMs,
  dayOffset,
  hourShift,
  windowMinutes,
  startHour,
  timeZone,
}: NeighbourPrefetch) => {
  const queryClient = useQueryClient();
  useEffect(() => {
    if (!enabled) return;
    const neighbours = [
      { hourShift: hourShift - 1, dayOffset },
      { hourShift: hourShift + 1, dayOffset },
      ...(dayOffset < FORWARD_DAYS ? [{ hourShift, dayOffset: dayOffset + 1 }] : []),
    ];
    for (const n of neighbours) {
      const w = guideWindow({ at: anchorMs, windowMinutes, startHour, timeZone, ...n });
      void queryClient.prefetchQuery(channelsApi.getChannelGuideQueryOptions(w));
    }
  }, [enabled, queryClient, anchorMs, dayOffset, hourShift, windowMinutes, startHour, timeZone]);
};

export { useNeighbourPrefetch };
