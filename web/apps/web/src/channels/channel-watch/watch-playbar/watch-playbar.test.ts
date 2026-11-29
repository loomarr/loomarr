import { describe, expect, it, vi } from "vitest";
import { channel as makeChannel } from "@/test/fixtures/channels";
import { watchPlaybar } from "./watch-playbar";

const channel = makeChannel();

const built = vi.hoisted(() => vi.fn(() => "playbar"));
vi.mock("@loomarr/ui/watching", () => ({ playbarFromTimeline: built }));

const live = { mode: "live" as const, lagSeconds: 0, noticeRevision: 0 };

describe("watchPlaybar", () => {
  it("reads the timeline against the server's clock, naming the channel by its number", () => {
    expect(watchPlaybar(channel, [], live, 5000, 4000)).toBe("playbar");

    expect(built).toHaveBeenLastCalledWith(
      expect.objectContaining({
        channel: expect.objectContaining({ name: channel.name, number: String(channel.number) }),
        nowMs: 5000,
        playheadMs: 4000,
      }),
    );
  });

  it("uses this machine's clock until the first read", () => {
    vi.spyOn(Date, "now").mockReturnValueOnce(9000);

    watchPlaybar(channel, [], live, undefined, 4000);

    expect(built).toHaveBeenLastCalledWith(expect.objectContaining({ nowMs: 9000 }));
  });
});
