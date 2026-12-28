import type { GuideAiring } from "@loomarr/api/models/guideAiring";
import type { GuideChannelTimeline } from "@loomarr/api/models/guideChannelTimeline";
import type { GuideOutputBody } from "@loomarr/api/models/guideOutputBody";
import { formatGuideTime, layoutGuide } from "@loomarr/core/guide";
import { SegmentedControl } from "@loomarr/design-system";
import { GuideNowNext, GuidePhoneHeader } from "@loomarr/ui/guide";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";

// The phone guide's Now/Next list (#2766, the Direction mock's variant C), on the mock's evening:
// 9:07 PM, with a show on, a break on, a channel still downloading, and one with nothing listed next.
const day = Date.UTC(2026, 6, 26, 0, 0);
const at = (minutes: number) => day + minutes * 60_000;
const now = at(21 * 60 + 7);

let block = 0;
const show = (start: number, stop: number, title: string, series?: string): GuideAiring => ({
  kind: "program",
  scheduleBlockId: `b${block++}`,
  series,
  startMs: at(start),
  stopMs: at(stop),
  title,
});
const commercials = (start: number, stop: number): GuideAiring => ({
  kind: "filler",
  scheduleBlockId: `b${block++}`,
  startMs: at(start),
  stopMs: at(stop),
  title: "",
});
const channel = (
  number: number,
  name: string,
  status: GuideChannelTimeline["status"],
  airings: GuideAiring[],
): GuideChannelTimeline => ({ airings, channelId: `ch${number}`, name, number, pendingCount: 0, status });

const evening = {
  channels: [
    channel(2, "Cartoon Classics", "live", [
      show(21 * 60 - 9, 21 * 60 + 13, "The Upside-Down Picnic", "Kettle Kids"),
      show(21 * 60 + 13, 21 * 60 + 35, "Snow Day for Gulls", "Kettle Kids"),
    ]),
    channel(5, "Sitcom Corner", "live", [
      commercials(21 * 60 + 3, 21 * 60 + 12),
      show(21 * 60 + 12, 21 * 60 + 34, "The Spare Key", "Two Doors Down"),
    ]),
    channel(7, "Matinee Westerns", "live", [
      show(20 * 60 + 40, 23 * 60 + 10, "A Quiet Day in Dry Gulch and the Long Ride Home Afterwards"),
    ]),
    channel(9, "Late Movies", "building", [commercials(20 * 60 + 30, 24 * 60)]),
  ],
  fromMs: at(20 * 60 + 37),
  timezone: "America/New_York",
  toMs: at(25 * 60 + 7),
} as GuideOutputBody;
const layout = layoutGuide(evening, now);

// Nothing on (#2787): off air with a known return, off air with none listed, and admin-paused.
const quiet = layoutGuide(
  {
    ...evening,
    channels: [
      channel(3, "Evening News", "live", [show(22 * 60, 22 * 60 + 30, "The Ten O'Clock Report")]),
      channel(4, "Quiet Hours", "empty", []),
      channel(6, "Holiday Films", "paused", [show(20 * 60 + 50, 22 * 60 + 40, "A Snowy Evening")]),
    ],
  } as GuideOutputBody,
  now,
);

const meta = {
  title: "Loomarr Components/Guide Now And Next",
  component: GuideNowNext,
  args: { layout, nowMs: now, onWatch: () => undefined },
  decorators: [
    // A phone's width, or a desktop's for the wide list.
    (Story, { args }) => (
      <div style={{ display: "flex", flexDirection: "column", height: 720, width: args.wide ? 1280 : 390 }}>
        <Story />
      </div>
    ),
  ],
  parameters: { layout: "fullscreen" },
} satisfies Meta<typeof GuideNowNext>;

type Story = StoryObj<typeof meta>;

const Evening: Story = {};

// Each channel's number block in its decade colour (#2767): the 1990s, 1980s and 1970s, and a
// channel with no single-decade era, which stays clear.
const decadeLayout = layoutGuide(
  {
    ...evening,
    channels: evening.channels.map((c, i) => {
      const decade = [1990, 1980, 1970, undefined][i];
      return decade === undefined ? c : { ...c, decade };
    }),
  },
  now,
);
const Decades: Story = { args: { layout: decadeLayout } };
const DecadesLight: Story = { args: { layout: decadeLayout }, globals: { theme: "light" } };

const VIEWS = [
  { label: "Now & next", value: "list" },
  { label: "Full grid", value: "grid" },
] as const;

// The page's heading with its view switch above the list, as the Guide page draws it on a phone.
const WithHeader: Story = {
  render: (args) => {
    const [view, setView] = useState<"grid" | "list">("list");
    return (
      <>
        <GuidePhoneHeader
          subtitle={`${formatGuideTime(now, "America/New_York")} · ${args.layout.channels.length} channels`}
          title="What's on"
        >
          <SegmentedControl
            accessibilityLabel="Guide view"
            onValueChange={setView}
            options={VIEWS}
            value={view}
          />
        </GuidePhoneHeader>
        <GuideNowNext {...args} />
      </>
    );
  },
};

// Off air until 10:00 PM, off air with nothing listed, and paused: no progress bar on any.
const NothingOn: Story = { args: { layout: quiet } };

// Nothing to play, and why (#3357): files not found, titles still to arrive, limits that rule the
// whole lineup out, and titles that are out of season.
const NothingToPlay: Story = {
  args: {
    layout: layoutGuide(
      {
        ...evening,
        channels: [
          {
            ...channel(3, "Harbour Tales", "empty", []),
            nothingToPlay: { reason: "files_not_found", titles: 4 },
            pendingCount: 4,
          },
          {
            ...channel(4, "Rainy Day Movies", "empty", []),
            nothingToPlay: { reason: "not_downloaded", titles: 6 },
          },
          {
            ...channel(6, "Tiny Matinee", "live", [commercials(20 * 60 + 30, 24 * 60)]),
            nothingToPlay: { reason: "ruled_out", titles: 2 },
          },
          {
            ...channel(8, "Winter Specials", "empty", []),
            nothingToPlay: { reason: "resting", titles: 5 },
          },
        ],
      },
      now,
    ),
  },
};

// Sitcom Corner and Late Movies are favourites, so they lead; each group runs by channel number.
const FavouritesFirst: Story = { args: { favouriteIds: ["ch9", "ch5"] } };

// The desktop list (the Direction mock's variant C, desktop): Channel, On now and Next in columns.
// The ⋯ for channel info shows on a row's hover or focus.
const Desktop: Story = {
  args: { onOpenChannelInfo: () => undefined, wide: true },
  render: (args) => {
    const [view, setView] = useState<"grid" | "list">("list");
    return (
      <>
        <GuidePhoneHeader
          subtitle={`${formatGuideTime(now, "America/New_York")} · ${args.layout.channels.length} channels`}
          title="What's on"
          wide
        >
          <SegmentedControl
            accessibilityLabel="Guide view"
            onValueChange={setView}
            options={VIEWS}
            value={view}
          />
        </GuidePhoneHeader>
        <GuideNowNext {...args} />
      </>
    );
  },
};

// A long Next title (#3406): the desktop row gives Next the same share as On now, and both sizes
// cut it with an ellipsis rather than wrap. The break on Sitcom Corner names its programme.
const longNextLayout = layoutGuide(
  {
    ...evening,
    channels: [
      channel(2, "Cartoon Classics", "live", [
        show(21 * 60 - 9, 21 * 60 + 13, "The Upside-Down Picnic", "Kettle Kids"),
        show(
          21 * 60 + 13,
          21 * 60 + 35,
          "The Runaway Teapot and the Very Long Walk Home Across the Meadow",
          "Kettle Kids",
        ),
      ]),
      ...evening.channels.slice(1),
    ],
  } as GuideOutputBody,
  now,
);
const LongNext: Story = { args: { layout: longNextLayout } };
const DesktopLongNext: Story = {
  args: { layout: longNextLayout, onOpenChannelInfo: () => undefined, wide: true },
};

// The desktop row's number block in each decade's colour, and clear for the channel with none.
const DesktopDecades: Story = {
  args: { layout: decadeLayout, onOpenChannelInfo: () => undefined, wide: true },
};

const DesktopNothingOn: Story = {
  args: { layout: quiet, onOpenChannelInfo: () => undefined, wide: true },
};

export default meta;
export {
  Decades,
  DecadesLight,
  Desktop,
  DesktopDecades,
  DesktopLongNext,
  DesktopNothingOn,
  Evening,
  FavouritesFirst,
  LongNext,
  NothingOn,
  NothingToPlay,
  WithHeader,
};
