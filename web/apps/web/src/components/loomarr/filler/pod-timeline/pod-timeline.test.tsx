import type { PodEntryDTO } from "@loomarr/api";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { PodTimeline } from "./pod-timeline";

const entry = (name: string, role: PodEntryDTO["role"], durationMs: number): PodEntryDTO => ({
  hash: `${name}-hash`,
  name,
  role,
  durationMs,
  isFallbackCard: false,
  path: name,
  tunarrProgramId: name,
});

describe("PodTimeline", () => {
  it("lays out bumper → ads → bumper segments with era context", () => {
    renderUi(
      <PodTimeline
        era={1990}
        audience="kids"
        entries={[
          entry("Open", "bumper", 5000),
          entry("Fizzbolt", "commercial", 30000),
          entry("Close", "bumper", 5000),
        ]}
      />,
    );
    expect(screen.getByRole("list", { name: /pod segments/i })).toBeInTheDocument();
    expect(screen.getAllByRole("listitem")).toHaveLength(3);
    // The full name and length are there for a screen reader and clipped away for the eye.
    expect(screen.getByText("Fizzbolt, 30s")).toHaveStyle({ position: "absolute", width: "1px" });
    expect(screen.getByText("1990s")).toBeInTheDocument();
    // Segments print words and a length, so no legend of codes is needed.
    expect(screen.getByText("Commercial, 30s")).toBeInTheDocument();
    expect(screen.getAllByText("Bumper, 5s")).toHaveLength(2);
    expect(screen.queryByText(/\bBMP\b|\bAD\b|=/)).not.toBeInTheDocument();
  });

  // An exact match is the quiet case: no chip, because there is nothing to explain.
  it("shows no match chip when the pod matched exactly", () => {
    renderUi(<PodTimeline matchLevel="exact" entries={[entry("Ad", "commercial", 30000)]} />);
    expect(screen.queryByText(/widened|ignored|bumper only/i)).not.toBeInTheDocument();
  });

  // Each rung of the §10 ladder names itself, so "why are my commercials wrong" is
  // answerable from the screen rather than from the logs.
  it.each([
    ["widened", "Era widened"],
    ["bumper_card", "Bumper only"],
  ] as const)("names the %s fallback level", (level, label) => {
    renderUi(<PodTimeline matchLevel={level} entries={[entry("Filler", "interstitial", 15000)]} />);
    expect(screen.getByText(label)).toBeInTheDocument();
  });

  // The embedded card carries no Tunarr program id; rendering it must not need one.
  it("renders the fallback card, which has no program id", () => {
    renderUi(
      <PodTimeline
        matchLevel="bumper_card"
        entries={[{ name: "We'll be right back", role: "bumper", durationMs: 5000, isFallbackCard: true }]}
      />,
    );
    expect(screen.getAllByRole("listitem")).toHaveLength(1);
  });

  it("offers a keyboard-accessible preview for a real clip but not the fallback card", async () => {
    const onPreview = vi.fn();
    const ad = entry("Fizzbolt", "commercial", 30000);
    renderUi(
      <PodTimeline
        entries={[
          ad,
          { name: "We'll be right back", role: "bumper", durationMs: 5000, isFallbackCard: true },
        ]}
        onPreview={onPreview}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /^Preview Fizzbolt, .*Commercial, 30s$/ }));
    expect(onPreview).toHaveBeenCalledWith(ad);
    expect(screen.queryByRole("button", { name: /Preview We'll be right back/i })).not.toBeInTheDocument();
  });

  it("names a clip the server withheld by its role, never a blank (#1980)", () => {
    renderUi(<PodTimeline entries={[entry("", "commercial", 30000)]} />);
    const segment = screen.getByRole("listitem");
    expect(segment).toHaveAttribute("title", expect.stringMatching(/^Commercial · /));
    expect(segment).toHaveTextContent(/^Commercial, /);
  });
});
