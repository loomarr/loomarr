import { renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { channel as makeChannel } from "@/test/fixtures/channels";
import { useSurfReadout } from "./use-surf-readout";

const surfing = vi.hoisted(() => ({ cards: undefined as object | undefined }));
vi.mock("@loomarr/ui/watching", () => ({
  surfCardsFromGuide: () => [],
  useSurfCards: () => surfing.cards,
}));

const channel = makeChannel();

const player = { catalog: [], flipKey: undefined };
const read = (digits: string | undefined, missed = false) =>
  renderHook(() => useSurfReadout(undefined, player, channel, { digits, missed, width: 3 })).result.current;

describe("useSurfReadout", () => {
  it("dashes the digits so far out to the longest channel number", () => {
    expect(read("4").readout).toEqual({ digits: "4––", missed: false });
  });

  it("shows a number no channel has as typed", () => {
    expect(read("9", true).readout).toEqual({ digits: "9", missed: true });
  });

  it("names the channel quietly while flipping, and passes the cards on", () => {
    surfing.cards = {};

    const shown = read(undefined);

    expect(shown.surf).toBe(surfing.cards);
    expect(shown.readout).toEqual({ digits: String(channel.number), name: channel.name, quiet: true });
    surfing.cards = undefined;
  });

  it("shows nothing with no entry and no flip", () => {
    expect(read(undefined)).toEqual({ readout: undefined, surf: undefined });
  });
});
