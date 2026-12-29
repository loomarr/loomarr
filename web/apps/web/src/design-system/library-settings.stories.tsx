import { type LibraryFolder, type LibraryScan, LibrarySettings } from "@loomarr/ui";
import type { Meta, StoryObj } from "@storybook/react-vite";

// Settings → Library when channels have nothing to play because Loomarr hasn't found their titles'
// files (#3357): it leads the status card and asks for the folder, or for time while files are added.

const NOW = Date.parse("2026-11-02T12:00:00Z");
const TV: LibraryFolder = {
  path: "/media/tv",
  inUse: true,
  readable: true,
  checkedAt: "2026-11-02T11:48:00Z",
  addedByHand: false,
  foundIn: [{ authority: "sonarr", path: "/tv" }],
};
const IDLE: LibraryScan = {
  enabled: true,
  step: "idle",
  stepNumber: 0,
  done: 0,
  total: 0,
  paused: false,
  quiet: false,
};
const nothing = () => undefined;

const meta = {
  title: "Loomarr Components/Library Settings",
  component: LibrarySettings,
  decorators: [
    (Story) => (
      <div style={{ boxSizing: "border-box", maxWidth: 860, padding: 24 }}>
        <Story />
      </div>
    ),
  ],
  args: {
    channelsOff: 3,
    checking: false,
    folders: [TV],
    health: "ok",
    held: [],
    hooks: [{ app: "sonarr", state: "registered" }],
    now: NOW,
    onAddFolder: async () => undefined,
    onCheckAgain: nothing,
    onConfirmRemoval: nothing,
    onMapFolder: nothing,
    onRefreshEverything: nothing,
    onRescan: nothing,
    onUseFolder: nothing,
    pathMap: [],
    scan: IDLE,
  },
  parameters: { layout: "fullscreen" },
} satisfies Meta<typeof LibrarySettings>;

type Story = StoryObj<typeof meta>;

const ChannelsWaiting: Story = {};
const ChannelWaitingWhileAdding: Story = {
  args: { channelsOff: 1, scan: { ...IDLE, step: "reading", stepNumber: 2, done: 25, total: 100 } },
};

export default meta;
export { ChannelsWaiting, ChannelWaitingWhileAdding };
