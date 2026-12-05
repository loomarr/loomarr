import * as channelsApi from "@loomarr/api/endpoints/channels";
import { unwrap } from "@loomarr/api/unwrap";
import { pluralize } from "@loomarr/core/format";
import {
  formatGuideTime,
  formatGuideTimeRange,
  type GuideSelection,
  layoutGuide,
  useGuideWindow,
} from "@loomarr/core/guide";
import { Action, SegmentedControl, Stack } from "@loomarr/design-system";
import { GuidePhoneHeader } from "@loomarr/ui/guide";
import { keepPreviousData, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useAuth } from "@/auth/use-auth";
import { ErrorState } from "@/components/loomarr/feedback/error-state";
import { PageHeader } from "@/components/loomarr/shell/page-header";
import { useDocumentTitle } from "@/lib/use-document-title";
import { usePhoneWidth } from "@/lib/use-phone-width";
import { useRouteContent } from "@/lib/use-route-content";
import { DEFAULT_WINDOW_MINUTES, guideHourOf, guideWindow } from "../guide-window";
import { useGuideDay } from "../use-guide-day";
import { GuideBody } from "./guide-body";
import {
  cachedGuideZone,
  dayOffsetOf,
  GUIDE_VIEWS,
  type GuideView,
  RETENTION_DAYS,
  reconcileSelection,
  WINDOW_CHOICES,
} from "./guide-page-model";
import { GuideRefreshNotice } from "./guide-refresh-notice";
import { GuideToolbar } from "./guide-toolbar";
import { useFailureFocus } from "./use-failure-focus";
import { useGuideAnswer } from "./use-guide-answer";
import { useNeighbourPrefetch } from "./use-neighbour-prefetch";

// The Guide — THE channels surface (§12), headed "Channels". One row per channel, time the
// shared axis. It answers both halves of the question in one place: "what do I have" and
// "what is on".
//
// It is also the door to **origination**: `✦ Add a channel` in the header and the "Dead air" empty
// state both go to the request page (/requests/new), where describe→approve lives under Requests.
// **Evolution** still lives on /channels/{id}; this page never re-originates.
//
// Answers what the per-channel Upcoming strip cannot: "what is on across ALL my channels right
// now?". Reads GET /v1/guide, which returns per-channel timelines with an explicit `kind` per
// block, so a programme, a commercial pod and a still-acquiring slot render as three different
// things rather than as one undifferentiated "gap".

// The grid is the shared `ui/guide` one (#1659, N7). The window always fits the grid's width, and
// the span picker below is how you see more or less time (it replaced zoom, #1659).

// The now-line advances CLIENT-SIDE (`useGuideWindow`'s `nowMs`). The browser already knows the
// wall clock, so pushing "time passed" over SSE would be pure waste — a frame per second per
// viewer to transmit something every client can compute. SSE is reserved for the genuine
// invalidation (a lineup changed).

const GuidePage = () => {
  // The tab is named for the nav item that opens it, as every other page's is.
  useDocumentTitle("Guide");
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { isAdmin } = useAuth();
  // Selection owns the grid's roving Tab stop; actual hover/focus owns its preview.
  // `?at=&channel=` (Home's Tonight rows, #2763) opens the grid on that day and hour with that
  // channel's programme selected. Read once, on mount: afterwards the controls own the window.
  const { view: viewParam, at: atParam, channel: channelParam } = useSearch({ from: "/_authed/guide" });
  const [selection, setSelection] = useState<GuideSelection | undefined>(() =>
    atParam !== undefined && channelParam ? { channelId: channelParam, anchorMs: atParam } : undefined,
  );
  const [timeZone, setTimeZone] = useState(() => cachedGuideZone(queryClient));
  // A phone opens on the shortest span: the compact grid (mocks 5d/5f) shows about an hour and a
  // half across, and four hours leave a half-hour programme a few pixels wide.
  const phoneWidth = usePhoneWidth();
  const [windowMinutes, setWindowMinutes] = useState<number>(() =>
    phoneWidth ? Number(WINDOW_CHOICES[0].value) : DEFAULT_WINDOW_MINUTES,
  );
  // `nowMs` drives the now-line and moves on its own timer. `anchorMs` pins TODAY's window so the
  // grid does not slide under the reader while they look at it: it advances only when the clock
  // nears the window's end (see `useGuideWindow`). The now-line moves; the axis stays put.
  // The guide opens on the Now/Next list, phone and desktop alike (#2787); `?view=grid` is the full
  // grid. The list always asks about now, and about a few hours so that "next" is usually listed;
  // the day, hour and span controls belong to the grid.
  const view: GuideView = viewParam === "grid" ? "grid" : "list";
  const setView = useCallback(
    (next: GuideView) =>
      void navigate({
        to: "/guide",
        search: (prev) => ({ ...prev, view: next === "grid" ? "grid" : undefined }),
        replace: true,
      }),
    [navigate],
  );
  const nowNextView = view === "list";
  const queryMinutes = nowNextView ? DEFAULT_WINDOW_MINUTES : windowMinutes;
  const { nowMs, anchorMs } = useGuideWindow(queryMinutes);
  const [dayOffset, setDayOffset] = useGuideDay({
    anchorMs,
    initialOffset: atParam === undefined ? 0 : dayOffsetOf(atParam, timeZone),
    minOffset: -RETENTION_DAYS,
    timeZone,
  });
  // Nudges the window by whole hours without changing the day — the ‹ › stepper. Kept separate
  // from `startHour` so stepping away from a chosen start hour is still relative to it.
  const [hourShift, setHourShift] = useState<number>(0);
  // null = "follow now" (the default). A number pins the window to that hour of the shown day,
  // which is how you ask "what airs at 7am?" without stepping there an hour at a time.
  const [startHour, setStartHour] = useState<number | null>(() =>
    atParam === undefined ? null : guideHourOf(atParam, timeZone),
  );
  // A precise start is a useful planning tool, but not a question most people ask on every
  // visit. It lives in a secondary row, and the trigger announces when a hidden non-default
  // remains active, so progressive disclosure never turns into invisible state.
  const [viewOptionsOpen, setViewOptionsOpen] = useState(false);
  const hasCustomView = startHour !== null;
  // Escape closes the panel, wherever focus is. An Escape that belongs to the open Start-hour list
  // (it is a portal, so its events reach here too) closes that list only.
  useEffect(() => {
    if (!viewOptionsOpen) return;
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      if (event.target instanceof Element && event.target.closest('[role="listbox"]')) return;
      setViewOptionsOpen(false);
    };
    document.addEventListener("keydown", closeOnEscape);
    return () => document.removeEventListener("keydown", closeOnEscape);
  }, [viewOptionsOpen]);

  // The window lives in guide-window.ts, shared with the route's prefetch loader: TODAY's start
  // is quantised to a minute so a hover-prefetch and the click that follows address the SAME
  // react-query key. An unquantised window recomputes `from` between the two and warms an entry
  // the page never reads — a prefetch that costs a request and saves nothing.
  const { from, to } = useMemo(
    () =>
      nowNextView
        ? guideWindow({
            at: anchorMs,
            dayOffset: 0,
            windowMinutes: queryMinutes,
            hourShift: 0,
            startHour: null,
          })
        : guideWindow({ at: anchorMs, dayOffset, windowMinutes, hourShift, startHour, timeZone }),
    [nowNextView, dayOffset, queryMinutes, windowMinutes, anchorMs, hourShift, startHour, timeZone],
  );

  // "Are we looking at the present?" — drives the NOW button's tone. Any of the three
  // re-framing controls being off-default means no.
  const atNow = dayOffset === 0 && hourShift === 0 && startHour === null;

  // `keepPreviousData`: a stepper/day/span change is a NEW query key, and without placeholder
  // data `guide.data` goes undefined until the server answers — the grid empties and the toolbar
  // (gated on `channels.length`) unmounts, so the operator stares at a blank page for the full
  // server latency (#1396). The previous window stays on screen, flagged by `isPlaceholderData`.
  const guide = channelsApi.useChannelGuide(
    { from, to },
    { query: { retry: false, placeholderData: keepPreviousData } },
  );

  useNeighbourPrefetch({
    enabled: guide.isSuccess && !guide.isPlaceholderData && !nowNextView,
    anchorMs,
    dayOffset,
    hourShift,
    windowMinutes,
    startHour,
    timeZone,
  });

  // Live update needs no listener here: a `channel` frame means a lineup actually changed (a
  // reconcile completed), and the SSE bus invalidates every cached `/v1/guide` window —
  // the one on screen and the prefetched neighbours alike. Deliberately not `title`: a title
  // becoming available fires BEFORE the backfill that places it, so refetching there would race
  // and often return the pre-backfill lineup.

  const { body, noticeUp, showingEarlierWindow, firstError, firstFailed } = useGuideAnswer({
    answered: unwrap(guide.data),
    error: guide.error,
    isSuccess: guide.isSuccess,
    isPlaceholderData: guide.isPlaceholderData,
  });
  // A cold page with nothing cached reads the device's zone until the first answer names the
  // household's.
  useEffect(() => {
    if (body?.timezone) setTimeZone(body.timezone);
  }, [body?.timezone]);
  // Rows count as content from any window, the previous one included: that is what stays on
  // screen while the next window loads.
  useRouteContent(body !== undefined);
  const channels = useMemo(() => body?.channels ?? [], [body]);
  // "Known empty", not "nothing loaded yet": during the first fetch `channels` is also [],
  // and treating that as empty would flash the empty state (and hide the header button)
  // before the guide has answered.
  const isEmpty = channels.length === 0 && !guide.isLoading;

  // The now-line and "on now" belong to TODAY: another day's window never contains nowMs, so
  // the shared layout draws neither there.
  // Laid out only when there are channels to lay out: an empty guide shows Dead air, and a body
  // without `channels` (which `channels` above already reads defensively) must not reach it.
  const layout = useMemo(
    () => (body && channels.length > 0 ? layoutGuide(body, nowMs) : undefined),
    [body, channels, nowMs],
  );
  const selected = useMemo(() => reconcileSelection(layout, selection, nowMs), [layout, selection, nowMs]);

  const gridDrawn = layout !== undefined && !nowNextView && !phoneWidth;
  const focusRequest = useFailureFocus(noticeUp || firstFailed, gridDrawn);

  // The phone grid's filters read the viewer's favourites and recents (#1778's lists), and the
  // Now/Next list puts the favourites first (#2787).
  const mine = channelsApi.useMyChannels({ query: { retry: false, enabled: phoneWidth || nowNextView } });
  const mineBody = unwrap(mine.data);
  const myChannels = useMemo(
    () =>
      mineBody && {
        favouriteIds: mineBody.favourites.map((f) => f.channelId),
        recentIds: mineBody.recent.map((r) => r.channelId),
      },
    [mineBody],
  );

  // A failed refetch of a Guide already on screen (an SSE invalidation, a window revisited) keeps it
  // and says it may be stale; only a Guide that never answered gives the page to the error.
  if (firstFailed) {
    return (
      <Stack padding={24}>
        <ErrorState error={firstError} onRetry={() => guide.refetch()} retrying={guide.isFetching} />
      </Stack>
    );
  }

  return (
    // No page padding and no gap: the mock's guide is a full-bleed surface whose header,
    // toolbar and grid are separated by RULES, not whitespace, and whose grid owns the only
    // scroll container. Padding here is what produced a page that scrolled horizontally
    // underneath a grid that had room.
    <Stack flexBasis="0%" flexGrow={1} flexShrink={1} minHeight={0}>
      {/* Row 1 — title + the one origination door, far right (mock: its own row). */}
      <PageHeader
        title="Guide"
        description="Every channel Loomarr manages, and what's on right now."
        actions={
          /* THE origination door (§12) — for both roles. It goes to the request page
            (/requests/new), where the describe→approve flow lives under Requests.

            The LABEL carries the role difference, not the presence: an admin adds a channel
            (their approval is the last step), a member requests one (an admin approves it).
            Same flow, same call — §7 enforces the gate server-side either way.

            ⚠ HIDDEN ON AN EMPTY GUIDE, because the empty state below already offers this
            exact action. Two buttons a few hundred pixels apart read as two different
            features, which is precisely how it landed for the maintainer on a fresh install. */
          !isEmpty && (
            <Action
              accessibilityRole="link"
              icon="suggest"
              render={<Link to="/requests/new" />}
              tone="suggest"
            >
              {isAdmin ? "Add a channel" : "Request a channel"}
            </Action>
          )
        }
      />

      {guide.error || noticeUp ? (
        <GuideRefreshNotice
          anchorMs={anchorMs}
          dayOffset={dayOffset}
          from={from}
          isFetching={guide.isFetching}
          onRetry={() => void guide.refetch()}
          showing={showingEarlierWindow && body ? body : undefined}
          timeZone={timeZone}
          to={to}
        />
      ) : null}

      {/* Row 2 — the everyday guide questions stay visible: which day, where now is, and how
          much time is on screen. Precise planning controls live in the secondary View row. */}
      {channels.length > 0 && (
        <GuidePhoneHeader
          // The page is headed "Guide" already; the grid's row says only which hours it shows.
          title={nowNextView ? "What's on" : undefined}
          subtitle={
            nowNextView
              ? `${formatGuideTime(nowMs, body?.timezone)} · ${pluralize(channels.length, "channel")}`
              : showingEarlierWindow && body
                ? formatGuideTimeRange(body.fromMs, body.toMs, body.timezone)
                : formatGuideTimeRange(from, to, body?.timezone)
          }
          wide={!phoneWidth}
        >
          <SegmentedControl
            accessibilityLabel="Guide view"
            onValueChange={setView}
            options={GUIDE_VIEWS}
            value={view}
          />
        </GuidePhoneHeader>
      )}

      {channels.length > 0 && !nowNextView && (
        <GuideToolbar
          anchorMs={anchorMs}
          atNow={atNow}
          dayOffset={dayOffset}
          hasCustomView={hasCustomView}
          setDayOffset={setDayOffset}
          setHourShift={setHourShift}
          setStartHour={setStartHour}
          setViewOptionsOpen={setViewOptionsOpen}
          setWindowMinutes={setWindowMinutes}
          startHour={startHour}
          timeZone={timeZone}
          viewOptionsOpen={viewOptionsOpen}
          windowMinutes={windowMinutes}
        />
      )}

      <GuideBody
        focusRequest={focusRequest}
        isAdmin={isAdmin}
        isEmpty={isEmpty}
        isPlaceholderData={guide.isPlaceholderData}
        layout={layout}
        myChannels={myChannels}
        nowMs={nowMs}
        nowNextView={nowNextView}
        onSelect={setSelection}
        phoneWidth={phoneWidth}
        selected={selected}
      />
    </Stack>
  );
};

export { GuidePage };
