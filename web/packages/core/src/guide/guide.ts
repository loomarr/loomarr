import type { GuideAiring } from "@loomarr/api/models/guideAiring";
import type { GuideChannelTimeline } from "@loomarr/api/models/guideChannelTimeline";
import type { GuideOutputBody } from "@loomarr/api/models/guideOutputBody";
import type { NothingToPlayReason } from "@loomarr/api/models/nothingToPlayReason";
import type { PodEntryDTO } from "@loomarr/api/models/podEntryDTO";
import type {
  GuideAiringLayout,
  GuideChannelLayout,
  GuideChannelState,
  GuideLayout,
  GuideNavigationDirection,
  GuideNavigationResult,
  GuideSelection,
  GuideWindow,
  GuideWindowArgs,
} from "./guide.type";

// Kept equal to the server's arrangement bucket so a prefetched window and its schedule expire
// together. The client does not depend on that equality for correctness.
const GUIDE_BUCKET_MS = 60_000;
const LOOKBACK_MINUTES = 30;
const DEFAULT_WINDOW_MINUTES = 240;

// The Guide's days and hours are the household's wall clock (the zone its axis is labelled in),
// not the device's: a phone in another zone, or a day a clock change makes 23 or 25 hours long,
// still opens "8 PM tomorrow" at 8 PM there. An undefined zone is the device's own.
const wallFormatters = new Map<string | undefined, Intl.DateTimeFormat>();
const wallClock = (at: number, timeZone?: string) => {
  let formatter = wallFormatters.get(timeZone);
  if (!formatter) {
    formatter = new Intl.DateTimeFormat("en-US", {
      timeZone,
      hourCycle: "h23",
      year: "numeric",
      month: "numeric",
      day: "numeric",
      hour: "numeric",
      minute: "numeric",
      second: "numeric",
    });
    wallFormatters.set(timeZone, formatter);
  }
  const part: Record<string, number> = {};
  for (const { type, value } of formatter.formatToParts(at)) part[type] = Number(value);
  return {
    year: part.year ?? 0,
    month: part.month ?? 1,
    day: part.day ?? 1,
    hour: (part.hour ?? 0) % 24,
    minute: part.minute ?? 0,
    second: part.second ?? 0,
  };
};

// How far a zone's wall clock runs ahead of UTC at a moment.
const zoneOffset = (at: number, timeZone?: string): number => {
  const w = wallClock(at, timeZone);
  return Date.UTC(w.year, w.month - 1, w.day, w.hour, w.minute, w.second) - Math.floor(at / 1000) * 1000;
};

// The moment a zone's wall clock reads a date at an hour, resolved as a Date or Temporal
// ("compatible") would: the two offsets either side of a clock change give two candidates; a
// repeated hour is the earlier one that reads right, and an hour the change skips is the later
// one (the hour moved forward by the gap).
const zonedTime = (year: number, month: number, day: number, hour: number, timeZone?: string): number => {
  const asUTC = Date.UTC(year, month - 1, day, hour);
  const first = asUTC - zoneOffset(asUTC, timeZone);
  const second = asUTC - zoneOffset(first, timeZone);
  const reads = (at: number) => {
    const w = wallClock(at, timeZone);
    return w.day === day && w.hour === hour;
  };
  const matches = [first, second].filter(reads);
  return matches.length ? Math.min(...matches) : Math.max(first, second);
};

// The household's wall-clock date and time at a moment (month from 1), for a picker that shows and
// edits times the way the household reads them.
const guideWallClock = (at: number, timeZone?: string) => wallClock(at, timeZone);

// The moment the household's wall clock reads a date and time, to the minute (month from 1).
const guideWallTime = (
  year: number,
  month: number,
  day: number,
  hour: number,
  minute: number,
  timeZone?: string,
) => zonedTime(year, month, day, hour, timeZone) + minute * 60_000;

// The household's date `days` after the one it is at a moment, as a UTC midnight to count with.
const wallDate = (at: number, days: number, timeZone?: string): Date => {
  const w = wallClock(at, timeZone);
  return new Date(Date.UTC(w.year, w.month - 1, w.day + days));
};

/** The moment the household's day `dayOffset` days from `at` reaches `hour` (midnight by default). */
const guideDayStart = (at: number, dayOffset: number, timeZone?: string, hour = 0): number => {
  const d = wallDate(at, dayOffset, timeZone);
  return zonedTime(d.getUTCFullYear(), d.getUTCMonth() + 1, d.getUTCDate(), hour, timeZone);
};

/** Whole household days from `nowMs`'s date to `atMs`'s. */
const guideDayOffset = (atMs: number, nowMs: number, timeZone?: string): number =>
  Math.round((wallDate(atMs, 0, timeZone).getTime() - wallDate(nowMs, 0, timeZone).getTime()) / 86_400_000);

/** The household's hour of the day at a moment. */
const guideHourOf = (at: number, timeZone?: string): number => wallClock(at, timeZone).hour;

/** Resolve the stable API window shared by route prefetch and every client presentation. */
const guideWindow = ({
  at,
  dayOffset,
  windowMinutes,
  hourShift,
  startHour,
  timeZone,
}: GuideWindowArgs): GuideWindow => {
  const span = windowMinutes * 60_000;
  const shift = hourShift * 3_600_000;

  if (startHour !== null) {
    const start = guideDayStart(at, dayOffset, timeZone, startHour) + shift;
    return { from: start, to: start + span };
  }
  const midnight = guideDayStart(at, dayOffset, timeZone);
  if (dayOffset === 0) {
    const start = Math.floor((at - LOOKBACK_MINUTES * 60_000 + shift) / GUIDE_BUCKET_MS) * GUIDE_BUCKET_MS;
    return { from: start, to: start + span };
  }
  return { from: midnight + shift, to: midnight + shift + span };
};

const defaultGuideWindow = (at: number): GuideWindow =>
  guideWindow({
    at,
    dayOffset: 0,
    windowMinutes: DEFAULT_WINDOW_MINUTES,
    hourShift: 0,
    startHour: null,
  });

// One formatter per zone: constructing an Intl.DateTimeFormat costs ~0.35 ms, and a 100-channel
// guide asks for hundreds of times on mount (measured on #1705: 143 ms of it uncached).
const guideTimeFormatters = new Map<string | undefined, Intl.DateTimeFormat>();

/** Household guide clocks are explicit and consistent across browser, mobile, and TV. */
const guideTimeFormatter = (timeZone?: string): Intl.DateTimeFormat => {
  let formatter = guideTimeFormatters.get(timeZone);
  if (!formatter) {
    formatter = new Intl.DateTimeFormat("en-US", {
      hour: "numeric",
      minute: "2-digit",
      hourCycle: "h12",
      timeZone,
    });
    guideTimeFormatters.set(timeZone, formatter);
  }
  return formatter;
};

const formatGuideTime = (at: number, timeZone?: string): string => guideTimeFormatter(timeZone).format(at);

/**
 * A time range as the mocks write it: AM/PM once at the end when both ends share it
 * ("8:50–9:39 PM"), on both ends when they differ ("11:30 PM–12:15 AM").
 */
const formatGuideTimeRange = (startMs: number, stopMs: number, timeZone?: string): string => {
  const formatter = guideTimeFormatter(timeZone);
  const start = formatter.formatToParts(startMs);
  const period = (parts: Intl.DateTimeFormatPart[]) => parts.find((part) => part.type === "dayPeriod")?.value;
  const stop = formatter.format(stopMs);
  if (period(start) !== period(formatter.formatToParts(stopMs)))
    return `${formatter.format(startMs)}–${stop}`;
  const clock = start
    .filter(
      (part) =>
        part.type === "hour" || part.type === "minute" || (part.type === "literal" && part.value === ":"),
    )
    .map((part) => part.value)
    .join("");
  return `${clock}–${stop}`;
};

/** Compact episode identity, including season zero specials and partially known metadata. */
const formatGuideEpisode = (season?: number, episode?: number): string | undefined => {
  const seasonLabel = season === undefined ? "" : `S${String(season).padStart(2, "0")}`;
  const episodeLabel = episode === undefined ? "" : `E${String(episode).padStart(2, "0")}`;
  return seasonLabel || episodeLabel ? `${seasonLabel}${episodeLabel}` : undefined;
};

const GUIDE_KIND_LABEL = {
  program: "Programme",
  filler: "Commercials",
  pending: "Coming soon",
  flex: "Filler",
} as const;

/**
 * The one name an airing goes by, wherever it is shown (Home, the Guide, the player's band, a
 * channel's page): "Series · Title", the title alone for a movie, or the kind's own word when the
 * airing has no title. The episode's number is a separate fact: `formatGuideEpisode`.
 */
const formatProgrammeTitle = (airing: Pick<GuideAiring, "kind" | "series" | "title">): string => {
  const title = airing.title.trim();
  if (!title) return GUIDE_KIND_LABEL[airing.kind];
  const series = airing.series?.trim();
  return series ? `${series} · ${title}` : title;
};

/**
 * The now line during a break: "Commercials", or "Commercials · <clip>" when the clip has a
 * viewer name. The server sends an empty name for a clip known only by its file (#1980).
 */
const guideFillerNowLabel = (entry?: Pick<PodEntryDTO, "name">): string => {
  const name = entry?.name.trim();
  return name ? `${GUIDE_KIND_LABEL.filler} · ${name}` : GUIDE_KIND_LABEL.filler;
};

/** One clip in a break's composition: "Fizzbolt · commercial", or just "Commercial" when unnamed. */
const guideFillerEntryLabel = (entry: Pick<PodEntryDTO, "role" | "name">): string => {
  const role = entry.role.replaceAll("_", " ");
  const name = entry.name.trim();
  return name ? `${name} · ${role}` : role.charAt(0).toUpperCase() + role.slice(1);
};

/**
 * A channel still downloading its titles, with no programme in the window: the one labelled state
 * the guide row and Home's card both show instead of a run of unlabelled breaks (#2727).
 * Undefined for a channel that has a programme to show or nothing on the way.
 */
const guideWaitingForTitles = (
  channel: Pick<GuideChannelTimeline, "airings" | "pendingCount" | "programCount">,
): string | undefined => {
  if (channel.pendingCount <= 0 || channel.airings.some((airing) => airing.kind === "program")) {
    return undefined;
  }
  const ready = channel.programCount ?? 0;
  return `Commercials until titles arrive · ${ready} of ${ready + channel.pendingCount} downloaded`;
};

// Short enough to show whole on a phone's channel tile.
const NOTHING_TO_PLAY: Record<NothingToPlayReason, string> = {
  files_not_found: "Files not found yet",
  not_downloaded: "Titles still to arrive",
  resting: "Nothing airs right now",
  ruled_out: "Nothing fits its limits",
};

const NOTHING_TO_PLAY_EXPLAINED: Record<NothingToPlayReason, string> = {
  files_not_found:
    "Loomarr hasn't found this channel's files yet. An admin can check the folders in Settings → Library.",
  not_downloaded:
    "Titles this channel is waiting for haven't arrived yet. It starts when one it can air is ready.",
  resting: "This channel's titles are out of season or kept for another time, so nothing airs right now.",
  ruled_out:
    "Nothing in this channel's lineup fits its limits. An admin can change them on the channel's page.",
};

/** Why a channel with nothing to play is off, and what puts it right, in full sentences (#3357). */
const explainNothingToPlay = (reason: NothingToPlayReason): string => NOTHING_TO_PLAY_EXPLAINED[reason];

/**
 * What a channel with no programme says in place of one, the same on Home and in every guide: why
 * it has nothing to play (#3357), or how its downloads are getting on while titles are on the way.
 * Undefined for a channel with a programme to show, or one nothing is known about.
 */
const guideOffAirLabel = (
  channel: Pick<GuideChannelTimeline, "airings" | "nothingToPlay" | "pendingCount" | "programCount">,
): string | undefined => {
  // A channel with a reason is off the air, so it has no commercials to promise meanwhile.
  const why = channel.nothingToPlay?.reason;
  return why ? NOTHING_TO_PLAY[why] : guideWaitingForTitles(channel);
};

/**
 * The programme a break leads back to: the next programme after it (#2761). A break is a badge on
 * that programme, never a title of its own. Undefined when no programme follows in the window.
 */
const guideBreakProgramme = <A extends Pick<GuideAiring, "kind" | "startMs">>(
  airings: readonly A[],
  breakAiring: Pick<GuideAiring, "stopMs">,
): A | undefined =>
  airings.find((airing) => airing.kind === "program" && airing.startMs >= breakAiring.stopMs);

/** Broadcast and health answer different questions and must not collapse into one status. */
const guideChannelState = (channel: GuideChannelTimeline): GuideChannelState => {
  let broadcast: GuideChannelState["broadcast"] = "off";
  if (channel.status === "live" || channel.status === "drifted") broadcast = "live";
  if (channel.status === "building") broadcast = "reconciling";

  // A channel off for another reason isn't waiting on its downloads, even with some still to come.
  const why = channel.nothingToPlay?.reason;
  const waits = channel.pendingCount > 0 && (!why || why === "not_downloaded");

  let health: GuideChannelState["health"] = null;
  if (channel.status === "building") health = "creating";
  else if (channel.status === "drifted") health = "drift";
  else if (channel.status === "detached") health = "error";
  else if (channel.status === "paused") health = "paused";
  else if (waits) health = "pending-slots";

  return { broadcast, health };
};

const clamp = (value: number, min: number, max: number): number => Math.min(max, Math.max(min, value));

/**
 * Add platform-neutral geometry to the generated guide response.
 *
 * Ratios are measured against the window the server actually served, not the one the client
 * requested. Airing order is preserved exactly; a presentation must not silently rearrange the
 * authoritative schedule. Blocks wholly outside the served window cannot render and are omitted.
 */
const layoutGuide = (source: GuideOutputBody, nowMs: number): GuideLayout => {
  const spanMs = Math.max(1, source.toMs - source.fromMs);

  const channels = source.channels.map((channel) => {
    const airings: GuideAiringLayout[] = [];
    for (const airing of channel.airings) {
      if (
        airing.stopMs <= source.fromMs ||
        airing.startMs >= source.toMs ||
        airing.stopMs <= airing.startMs
      ) {
        continue;
      }

      const clippedStartMs = clamp(airing.startMs, source.fromMs, source.toMs);
      const clippedStopMs = clamp(airing.stopMs, source.fromMs, source.toMs);
      const isOnNow = airing.startMs <= nowMs && nowMs < airing.stopMs;
      airings.push({
        source: airing,
        channelId: channel.channelId,
        scheduleBlockId: airing.scheduleBlockId,
        startRatio: (clippedStartMs - source.fromMs) / spanMs,
        widthRatio: (clippedStopMs - clippedStartMs) / spanMs,
        clippedStartMs,
        clippedStopMs,
        startsBeforeWindow: airing.startMs < source.fromMs,
        endsAfterWindow: airing.stopMs > source.toMs,
        isOnNow,
        progressRatio: isOnNow
          ? clamp((nowMs - airing.startMs) / (airing.stopMs - airing.startMs), 0, 1)
          : undefined,
      });
    }
    return { source: channel, airings };
  });

  return {
    source,
    fromMs: source.fromMs,
    toMs: source.toMs,
    timezone: source.timezone,
    channels,
  };
};

const distanceFromAiring = (airing: GuideAiringLayout, atMs: number): number => {
  if (airing.source.startMs <= atMs && atMs < airing.source.stopMs) return 0;
  if (atMs < airing.source.startMs) return airing.source.startMs - atMs;
  return atMs - airing.source.stopMs;
};

const nearestAiring = (channel: GuideChannelLayout, atMs: number): GuideAiringLayout | undefined => {
  const containing = channel.airings.find(
    (airing) => airing.source.startMs <= atMs && atMs < airing.source.stopMs,
  );
  if (containing) return containing;

  let nearest: GuideAiringLayout | undefined;
  let nearestDistance = Number.POSITIVE_INFINITY;
  for (const airing of channel.airings) {
    const distance = distanceFromAiring(airing, atMs);
    if (distance < nearestDistance) {
      nearest = airing;
      nearestDistance = distance;
    }
  }
  return nearest;
};

/** Build a focus target for a channel while retaining the requested time column. */
const guideSelectionForChannel = (
  layout: GuideLayout,
  channelId: string,
  anchorMs: number,
): GuideSelection | undefined => {
  const channel = layout.channels.find((candidate) => candidate.source.channelId === channelId);
  if (!channel) return undefined;
  const airing = nearestAiring(channel, anchorMs);
  return {
    channelId,
    scheduleBlockId: airing?.scheduleBlockId,
    anchorMs,
  };
};

/**
 * Type-to-jump: the channel a typed query names. Digits name a channel number (an exact number
 * before one it only prefixes). Letters name a channel from the start of its name, else from the
 * start of any word, and search on from `fromChannelId`: one letter moves past it, so typing the
 * same letter again cycles, while a longer query keeps it while it still matches.
 */
const guideChannelForTypeahead = (
  layout: GuideLayout,
  query: string,
  fromChannelId?: string,
): string | undefined => {
  const typed = query.trim().toLowerCase();
  if (!typed) return undefined;
  const channels = layout.channels.map((channel) => channel.source);

  if (/^\d+$/.test(typed)) {
    const exact = channels.find((channel) => String(channel.number) === typed);
    return (exact ?? channels.find((channel) => String(channel.number).startsWith(typed)))?.channelId;
  }

  const current = channels.findIndex((channel) => channel.channelId === fromChannelId);
  const start = current < 0 ? 0 : typed.length === 1 ? current + 1 : current;
  const rotated = [...channels.slice(start), ...channels.slice(0, start)];
  const byName = rotated.find((channel) => channel.name.toLowerCase().startsWith(typed));
  const byWord = rotated.find((channel) =>
    channel.name
      .toLowerCase()
      .split(/\s+/)
      .some((word) => word.startsWith(typed)),
  );
  return (byName ?? byWord)?.channelId;
};

const horizontalSelection = (
  channel: GuideChannelLayout,
  selection: GuideSelection,
  direction: "left" | "right",
): GuideNavigationResult => {
  const currentIndex = selection.scheduleBlockId
    ? channel.airings.findIndex((airing) => airing.scheduleBlockId === selection.scheduleBlockId)
    : -1;
  const current =
    currentIndex >= 0 ? channel.airings[currentIndex] : nearestAiring(channel, selection.anchorMs);
  const resolvedIndex = current ? channel.airings.indexOf(current) : -1;
  const nextIndex = resolvedIndex + (direction === "left" ? -1 : 1);
  const next = channel.airings[nextIndex];
  if (!next) return { selection, boundary: direction };

  return {
    selection: {
      channelId: selection.channelId,
      scheduleBlockId: next.scheduleBlockId,
      anchorMs: next.source.startMs + (next.source.stopMs - next.source.startMs) / 2,
    },
  };
};

/**
 * Resolve one grid move. Platform adapters own key/focus events and use boundary results to enter
 * filters or surrounding chrome; the time-column and block-neighbor rules remain identical.
 */
const moveGuideSelection = (
  layout: GuideLayout,
  selection: GuideSelection,
  direction: GuideNavigationDirection,
): GuideNavigationResult => {
  const rowIndex = layout.channels.findIndex((channel) => channel.source.channelId === selection.channelId);
  if (rowIndex < 0) return { selection, boundary: direction };

  const currentChannel = layout.channels[rowIndex];
  if (!currentChannel) return { selection, boundary: direction };
  if (direction === "left" || direction === "right") {
    return horizontalSelection(currentChannel, selection, direction);
  }

  const targetIndex = rowIndex + (direction === "up" ? -1 : 1);
  const targetChannel = layout.channels[targetIndex];
  if (!targetChannel) return { selection, boundary: direction };

  const targetAiring = nearestAiring(targetChannel, selection.anchorMs);
  return {
    selection: {
      channelId: targetChannel.source.channelId,
      scheduleBlockId: targetAiring?.scheduleBlockId,
      anchorMs: selection.anchorMs,
    },
  };
};

export {
  DEFAULT_WINDOW_MINUTES,
  defaultGuideWindow,
  explainNothingToPlay,
  formatGuideEpisode,
  formatGuideTime,
  formatGuideTimeRange,
  formatProgrammeTitle,
  GUIDE_BUCKET_MS,
  guideBreakProgramme,
  guideChannelForTypeahead,
  guideChannelState,
  guideDayOffset,
  guideDayStart,
  guideFillerEntryLabel,
  guideFillerNowLabel,
  guideHourOf,
  guideOffAirLabel,
  guideSelectionForChannel,
  guideTimeFormatter,
  guideWaitingForTitles,
  guideWallClock,
  guideWallTime,
  guideWindow,
  LOOKBACK_MINUTES,
  layoutGuide,
  moveGuideSelection,
};
