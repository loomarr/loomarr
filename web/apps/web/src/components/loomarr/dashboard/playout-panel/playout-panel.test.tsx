import type { ChannelHealth, PlayoutStatus } from "@loomarr/api";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { PlayoutPanel } from "./playout-panel";

// The merged dashboard playout panel: GPU/LLM-contention header + one row per channel. What is
// pinned here is the merge's promises — the human channel label (not the raw id), the id kept
// behind an affordance, the folded-in throughput/cold-start, and the contention badge.

const channel = (over: Partial<ChannelHealth> = {}): ChannelHealth => ({
  channelId: "ch_9bd1fd7609b5f925",
  number: 3,
  name: "1980s Action Heroes",
  target: "browser",
  viewers: 2,
  bufferedMs: 7_000,
  encoder: "h264_nvenc",
  hardware: true,
  mode: "transcode",
  speed: 3.2,
  health: "ok",
  reason: "Encoding comfortably ahead of realtime.",
  coldStartMs: 1_300,
  ...over,
});

const status = (over: Partial<PlayoutStatus> = {}): PlayoutStatus =>
  ({
    running: true,
    capability: { encoder: "h264_nvenc", hardware: true, maxChannels: 4 },
    gpu: { name: "NVIDIA GeForce RTX 3080 Ti", vramGiB: 12, contended: false },
    channels: [channel()],
    ...over,
  }) as PlayoutStatus;

describe("PlayoutPanel", () => {
  it("shows the human channel label, not the raw id", () => {
    renderUi(<PlayoutPanel status={status()} />);
    expect(screen.getByText("#3 · 1980s Action Heroes")).toBeInTheDocument();
    // The raw id is not shown as plain row text — it lives behind the info affordance.
    expect(screen.queryByText("ch_9bd1fd7609b5f925")).not.toBeInTheDocument();
  });

  it("keeps the raw id reachable behind an info control", () => {
    renderUi(<PlayoutPanel status={status()} />);
    // The affordance is labelled with the id so it is discoverable + accessible without opening it.
    expect(screen.getByRole("button", { name: /Channel id ch_9bd1fd7609b5f925/ })).toBeInTheDocument();
  });

  it("falls back to the id when the channel has no name", () => {
    renderUi(<PlayoutPanel status={status({ channels: [channel({ name: "", number: 0 })] })} />);
    expect(screen.getByText("ch_9bd1fd7609b5f925")).toBeInTheDocument();
  });

  it("folds in throughput and cold-start on the row", () => {
    renderUi(<PlayoutPanel status={status()} />);
    expect(screen.getByText(/2 viewers/)).toBeInTheDocument();
    expect(screen.getByText(/transcode · h264_nvenc/)).toBeInTheDocument();
    expect(screen.getByText(/1\.3s to play/)).toBeInTheDocument();
  });

  it("accepts a task-specific title while keeping the dashboard default", () => {
    const { rerender } = renderUi(<PlayoutPanel status={status()} />);
    expect(screen.getByRole("heading", { name: "Playout" })).toBeInTheDocument();

    rerender(<PlayoutPanel title="Current playback" status={status()} />);
    expect(screen.getByRole("heading", { name: "Current playback" })).toBeInTheDocument();
  });

  it("flags GPU contention with a badge", () => {
    renderUi(
      <PlayoutPanel
        status={status({
          gpu: { name: "GPU", vramGiB: 12, llmModel: "qwen3:8b", llmVramGiB: 5.6, contended: true },
        })}
      />,
    );
    expect(screen.getByText("LLM sharing VRAM")).toBeInTheDocument();
  });

  it("reports retained VAAPI hardware capability without requiring VRAM telemetry", () => {
    renderUi(
      <PlayoutPanel
        status={status({
          capability: { encoder: "h264_vaapi", hardware: true, maxChannels: 3 },
          gpu: { contended: false },
          channels: [],
        })}
      />,
    );
    expect(screen.getByText("Hardware encoding · h264_vaapi · 3 channels")).toBeInTheDocument();
    expect(screen.queryByText(/no GPU on this host/i)).not.toBeInTheDocument();
  });

  it("reports a capability probe that selected software", () => {
    renderUi(
      <PlayoutPanel
        status={status({
          capability: { encoder: "libx264", hardware: false, maxChannels: 1 },
          gpu: { contended: false },
          channels: [],
        })}
      />,
    );
    expect(screen.getByText("Software encoding · libx264 · 1 channel")).toBeInTheDocument();
  });

  it("says so when no channel is streaming", () => {
    renderUi(<PlayoutPanel status={status({ channels: [] })} />);
    expect(screen.getByText("No channels are streaming right now.")).toBeInTheDocument();
  });

  it("distinguishes a Tunarr-backed install from unhealthy channels", () => {
    renderUi(<PlayoutPanel status={status({ running: false, channels: [] })} />);
    expect(screen.getByText(/Tunarr is\./)).toBeInTheDocument();
    expect(screen.getByText("Tunarr")).toBeInTheDocument();
  });

  it("names Loomarr as the owner of internal playback", () => {
    renderUi(<PlayoutPanel status={status()} />);
    expect(screen.getByText("Loomarr")).toBeInTheDocument();
  });
});
