import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { ChannelProgramming } from "./channel-programming";

// The blocks are tested on their own; this covers what the page itself decides.
const rules = vi.hoisted(() => ({
  draft: {},
  setDraft: vi.fn(),
  isDirty: false,
  isApplying: false,
  apply: vi.fn(),
  discard: vi.fn(),
}));
vi.mock("@/channels/use-channel-rules-draft", () => ({ useChannelRulesDraft: () => rules }));
vi.mock("@/channels/use-household-time-zone", () => ({ useHouseholdTimeZone: () => "UTC" }));
vi.mock("@loomarr/api/endpoints/channels", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@loomarr/api/endpoints/channels")>()),
  useGetProgrammingVocabulary: () => ({ data: undefined }),
  usePreviewChannelCycle: () => ({ data: undefined }),
}));
vi.mock("@/components/loomarr/ai/refine-panel", () => ({ RefinePanel: () => null }));
vi.mock("@/components/loomarr/channels/channel-auto-curate", () => ({ ChannelAutoCurate: () => null }));
vi.mock("@/components/loomarr/channels/channel-collections-scope", () => ({
  ChannelCollectionsScope: () => null,
}));
vi.mock("@/components/loomarr/channels/channel-cycle-preview", () => ({ ChannelCyclePreview: () => null }));
vi.mock("@/components/loomarr/channels/channel-defaults-summary", () => ({
  ChannelDefaultsSummary: () => null,
}));
vi.mock("@/components/loomarr/channels/channel-lineup-editor", () => ({ ChannelLineupEditor: () => null }));
vi.mock("@/components/loomarr/channels/channel-policy-fields", () => ({ ChannelPolicyFields: () => null }));
vi.mock("@/components/loomarr/channels/channel-programming-changes", () => ({
  ChannelProgrammingChanges: () => null,
}));
vi.mock("@/components/loomarr/channels/channel-series-scope", () => ({ ChannelSeriesScope: () => null }));

const renderPage = () =>
  renderUi(
    <ChannelProgramming
      channelId="ch1"
      channelName="Saturday Cartoons"
      lineup={[]}
      onPolicyChange={vi.fn()}
      onRefined={vi.fn()}
      policy={{}}
    />,
  );

describe("ChannelProgramming", () => {
  it("says the preview shows the saved schedule while the rules are untouched", async () => {
    rules.isDirty = false;
    renderPage();
    await userEvent.click(screen.getByRole("button", { name: /Preview schedule/ }));
    expect(screen.getByText("Showing the saved, on-air schedule.")).toBeInTheDocument();
  });

  it("says the preview follows the draft while the rules are unsaved", async () => {
    rules.isDirty = true;
    renderPage();
    await userEvent.click(screen.getByRole("button", { name: /Preview schedule/ }));
    expect(screen.getByText(/Previewing the unsaved rules draft/)).toBeInTheDocument();
  });
});
