import type { SplitReviewProposalDTO, SplitSegment } from "@loomarr/api";
import { renderUi } from "@loomarr/test-support";
import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { SplitReviewEditor } from "./split-review-editor";

// Two ordinary segments plus one carrying every flag the review must surface (§10 V34):
// an ungrounded era guess, a duplicate flag, an unsplittable marker, and a transcript.
const seg = (over: Partial<SplitSegment> = {}): SplitSegment => ({
  index: 0,
  startMs: 0,
  endMs: 30000,
  name: "Segment",
  ...over,
});

const proposal: SplitReviewProposalDTO = {
  id: "sp-1",
  clipHash: "comp-hash",
  createdAt: "2026-07-25T20:00:00Z",
  checkedLanguages: [],
  currentLanguages: [],
  segments: [
    seg({
      index: 0,
      startMs: 0,
      endMs: 30000,
      name: "First ad",
      era: 1990,
      audience: "kids",
      category: "toys",
      language: "en",
      languageChecked: true,
    }),
    seg({
      index: 1,
      startMs: 30000,
      endMs: 61000,
      name: "Second ad",
      suggestedEra: 1985,
      language: "none",
      languageChecked: true,
    }),
    seg({
      index: 2,
      startMs: 61000,
      endMs: 150000,
      name: "Long block",
      dupOf: "clip-gloopers.mp4",
      unsplittable: true,
      transcript: "[01:01] And now a word from our sponsor.",
      languageChecked: true,
      languageReason: "failed",
      languageNote: "Language could not be checked",
    }),
  ],
};

const renderEditor = (onConfirm = vi.fn(), onBack = vi.fn()) => {
  renderUi(<SplitReviewEditor proposal={proposal} onConfirm={onConfirm} onBack={onBack} />);
  return { onConfirm, onBack };
};

const openClip = (position: number): HTMLElement => {
  const trigger = screen.getAllByRole("button", { name: /open clip/i })[position - 1];
  if (!trigger) throw new Error(`clip ${position} trigger was not rendered`);
  fireEvent.click(trigger);
  return screen.getByRole("dialog");
};

// The payload the editor hands the page — this IS the body the page POSTs to /confirm,
// so these tests assert on it rather than on pixels.
const confirmed = (onConfirm: ReturnType<typeof vi.fn>): SplitSegment[] => {
  if (screen.queryByRole("dialog")) fireEvent.click(screen.getByRole("button", { name: "Close" }));
  fireEvent.click(screen.getByRole("button", { name: /keep clips/i }));
  expect(onConfirm).toHaveBeenCalledOnce();
  return onConfirm.mock.calls[0]?.[0] as SplitSegment[];
};

describe("SplitReviewEditor", () => {
  it("keeps the reel stable while the selected clip is edited in the shared sheet", async () => {
    const user = userEvent.setup();
    renderEditor();

    const firstTrigger = screen.getByRole("button", { name: /open clip .*#1.*first ad/i });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Name")).not.toBeInTheDocument();

    await user.click(firstTrigger);
    expect(await screen.findByRole("dialog", { name: "First ad" })).toBeInTheDocument();
    expect(screen.getByLabelText("Name")).toHaveValue("First ad");

    await user.click(screen.getByRole("button", { name: "Next clip" }));
    expect(screen.getByRole("dialog", { name: "Second ad" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(firstTrigger).toHaveFocus();
  });

  it("renders each segment's name, mm:ss cuts, duration and tag chips", () => {
    renderEditor();
    const first = openClip(1);
    expect(within(first).getByLabelText("Name")).toHaveValue("First ad");
    expect(within(first).getByLabelText("Start (mm:ss)")).toHaveValue("00:00");
    expect(within(first).getByLabelText("End (mm:ss)")).toHaveValue("00:30");
    expect(within(first).getByText(/00:00–00:30 · 30s/)).toBeInTheDocument();
    expect(within(first).getByText("1990s")).toBeInTheDocument();
    expect(within(first).getByText("Kids")).toBeInTheDocument();
    expect(within(first).getByText("toys")).toBeInTheDocument();
    expect(within(first).getByText("English")).toBeInTheDocument();
    fireEvent.click(within(first).getByRole("button", { name: "Next clip" }));
    const second = screen.getByRole("dialog");
    expect(within(second).getByText("No speech")).toBeInTheDocument();
    fireEvent.click(within(second).getByRole("button", { name: "Next clip" }));
    const third = screen.getByRole("dialog");
    expect(within(third).getByText(/speech recognition had a problem/i)).toBeInTheDocument();
  });

  it("distinguishes recognition that is not set up from a genuinely inconclusive result", () => {
    renderUi(
      <SplitReviewEditor
        proposal={{
          ...proposal,
          segments: [
            seg({
              name: "Not checked",
              languageChecked: true,
              languageReason: "unavailable",
              languageNote: "the local language model is not configured",
            }),
            seg({
              index: 1,
              name: "Not clear",
              languageChecked: true,
              languageReason: "inconclusive",
            }),
          ],
        }}
        onConfirm={vi.fn()}
        onBack={vi.fn()}
      />,
    );

    const first = openClip(1);
    expect(within(first).getByText(/speech recognition isn’t set up/i)).toBeInTheDocument();
    fireEvent.click(within(first).getByRole("button", { name: "Next clip" }));
    expect(
      within(screen.getByRole("dialog")).getByText(/couldn’t confidently identify the language/i),
    ).toBeInTheDocument();
  });

  it("renders the duplicate flag, the unsplittable marker, and the transcript behind a toggle", () => {
    renderEditor();
    const third = openClip(3);
    expect(within(third).getByText(/already in your library: clip-gloopers\.mp4/i)).toBeInTheDocument();
    expect(within(third).getByText(/may have missed a cut/i)).toBeInTheDocument();
    fireEvent.click(within(third).getByText(/^details$/i));
    expect(within(third).getByText(/word from our sponsor/)).toBeInTheDocument();
  });

  it("says so when a clip could not be checked against the library, and not when it was", () => {
    renderUi(
      <SplitReviewEditor
        proposal={{
          ...proposal,
          segments: [
            seg({ index: 0, name: "Unchecked ad", dedupUnchecked: true }),
            seg({ index: 1, startMs: 30000, endMs: 60000, name: "Checked ad" }),
            seg({
              index: 2,
              startMs: 60000,
              endMs: 90000,
              name: "Known copy",
              dupOf: "clip-gloopers.mp4",
              dedupUnchecked: true,
            }),
          ],
        }}
        onConfirm={vi.fn()}
        onBack={vi.fn()}
      />,
    );
    const first = openClip(1);
    expect(within(first).getByText(/couldn’t check this clip against your library/i)).toBeInTheDocument();
    fireEvent.click(within(first).getByRole("button", { name: "Next clip" }));
    const second = screen.getByRole("dialog");
    expect(within(second).queryByText(/couldn’t check this clip/i)).not.toBeInTheDocument();
    fireEvent.click(within(second).getByRole("button", { name: "Next clip" }));
    const third = screen.getByRole("dialog");
    // A finding outranks the missing check: a known copy says what it copies, nothing more.
    expect(within(third).getByText(/already in your library: clip-gloopers\.mp4/i)).toBeInTheDocument();
    expect(within(third).queryByText(/couldn’t check this clip/i)).not.toBeInTheDocument();
  });

  it("keeps automatic naming evidence quietly under Details", () => {
    renderUi(
      <SplitReviewEditor
        proposal={{
          ...proposal,
          segments: [
            seg({
              name: "Playstack Toys commercial",
              nameOrigin: "model-proposed",
              nameEvidence: "PLAYSTACK TOYS — THE BIGGEST TOY STORE IN TOWN",
            }),
          ],
        }}
        onConfirm={vi.fn()}
        onBack={vi.fn()}
      />,
    );

    const row = openClip(1);
    const detailText = within(row).getByText(/name suggested from this clip/i);
    expect(detailText.closest("details")).not.toHaveAttribute("open");
    fireEvent.click(within(row).getByText(/^details$/i));
    expect(detailText.closest("details")).toHaveAttribute("open");
    expect(detailText).toHaveTextContent(/PLAYSTACK TOYS — THE BIGGEST TOY STORE IN TOWN/);
  });

  it("explains the automatic hold and shows the boundary evidence", () => {
    renderUi(
      <SplitReviewEditor
        proposal={{
          ...proposal,
          segments: [
            seg({
              name: "Needs classification",
              holdReason: "a segment could not be classified",
              boundaryConfidence: 90,
              startEvidence: "reel edge",
              endEvidence: "black + silence",
            }),
          ],
        }}
        onConfirm={vi.fn()}
        onBack={vi.fn()}
      />,
    );

    const row = openClip(1);
    expect(
      within(row).getByText(/take a closer look: a segment could not be classified/i),
    ).toBeInTheDocument();
    expect(within(row).getByText(/cut confidence 90%/i)).toBeInTheDocument();
    expect(within(row).getByText(/start: reel edge/i)).toBeInTheDocument();
    expect(within(row).getByText(/end: black \+ silence/i)).toBeInTheDocument();
  });

  it("confirms the edited cut list — names and mm:ss times parsed back to ms", () => {
    const { onConfirm } = renderEditor();
    const first = openClip(1);
    fireEvent.change(within(first).getByLabelText("Name"), { target: { value: "Fizzbolt" } });
    fireEvent.change(within(first).getByLabelText("Start (mm:ss)"), { target: { value: "0:02" } });
    fireEvent.change(within(first).getByLabelText("End (mm:ss)"), { target: { value: "0:32" } });

    const payload = confirmed(onConfirm);
    expect(payload).toHaveLength(3);
    expect(payload[0]).toMatchObject({
      index: 0,
      name: "Fizzbolt",
      nameOrigin: "operator-edited",
      startMs: 2000,
      endMs: 32000,
    });
    expect(payload[0]?.nameEvidence).toBeUndefined();
  });

  it("clears machine naming evidence when the exact span changes", () => {
    const onConfirm = vi.fn();
    renderUi(
      <SplitReviewEditor
        proposal={{
          ...proposal,
          segments: [
            seg({
              name: "Playstack Toys commercial",
              nameOrigin: "model-proposed",
              nameEvidence: "PLAYSTACK TOYS",
            }),
          ],
        }}
        onConfirm={onConfirm}
        onBack={vi.fn()}
      />,
    );
    openClip(1);
    fireEvent.change(screen.getByLabelText("Start (mm:ss)"), { target: { value: "0:02" } });

    const payload = confirmed(onConfirm);
    expect(payload[0]).toMatchObject({ name: "Playstack Toys commercial", nameOrigin: "operator-edited" });
    expect(payload[0]?.nameEvidence).toBeUndefined();
  });

  it("dropping a segment removes it from the payload and renumbers the rest", () => {
    const { onConfirm } = renderEditor();
    const first = openClip(1);
    fireEvent.click(within(first).getByRole("button", { name: /^remove$/i }));

    const payload = confirmed(onConfirm);
    expect(payload).toHaveLength(2);
    expect(payload[0]).toMatchObject({ index: 0, name: "Second ad", startMs: 30000 });
    expect(payload[1]).toMatchObject({ index: 1, name: "Long block" });
  });

  it("merging with next concatenates the spans into one segment", () => {
    const { onConfirm } = renderEditor();
    const first = openClip(1);
    fireEvent.click(within(first).getByRole("button", { name: /join next/i }));

    const payload = confirmed(onConfirm);
    expect(payload).toHaveLength(2);
    // The merged span runs from the first segment's start to the SECOND's end, keeping
    // the first's name; the second segment is gone from the list.
    expect(payload[0]).toMatchObject({ index: 0, name: "First ad", startMs: 0, endMs: 61000 });
    expect(payload[0]).toMatchObject({ language: "", languageChecked: false });
    expect(payload[0]).toMatchObject({ nameOrigin: "operator-edited" });
    expect(payload[0]?.nameEvidence).toBeUndefined();
    expect(payload[1]).toMatchObject({ index: 1, name: "Long block" });
  });

  it("clears the displayed language evidence when a cut boundary changes", () => {
    renderEditor();
    const first = openClip(1);
    fireEvent.change(within(first).getByLabelText("Start (mm:ss)"), { target: { value: "0:02" } });

    expect(within(first).queryByText("English")).not.toBeInTheDocument();
    expect(within(first).getByText(/language will be checked again/i)).toBeInTheDocument();
  });

  it("accepting an era suggestion grounds it as the segment's era; rejecting clears it", () => {
    const accept = renderEditor();
    const second = openClip(2);
    fireEvent.click(within(second).getByRole("button", { name: /use 1985/i }));

    const payload = confirmed(accept.onConfirm);
    expect(payload[1]).toMatchObject({ era: 1985, suggestedEra: undefined });
  });

  it("rejecting an era suggestion drops the guess without setting an era", () => {
    const { onConfirm } = renderEditor();
    const second = openClip(2);
    fireEvent.click(within(second).getByRole("button", { name: /not right/i }));

    const payload = confirmed(onConfirm);
    expect(payload[1]?.era).toBeUndefined();
    expect(payload[1]?.suggestedEra).toBeUndefined();
  });

  it("refuses to confirm an unparseable or inverted span", () => {
    const { onConfirm } = renderEditor();
    const first = openClip(1);
    fireEvent.change(within(first).getByLabelText("End (mm:ss)"), { target: { value: "not-a-time" } });
    expect(within(first).getByText(/invalid span/i)).toBeInTheDocument();
    fireEvent.click(within(first).getByRole("button", { name: "Close" }));
    expect(screen.getByRole("button", { name: /keep clips/i })).toBeDisabled();
    expect(onConfirm).not.toHaveBeenCalled();
  });

  it("warns when an edited cut is below the resolved catalog floor", () => {
    renderUi(
      <SplitReviewEditor
        proposal={{ ...proposal, segments: [seg({ endMs: 8_000, name: "Short legacy cut" })] }}
        minClipDurationMs={10_000}
        onConfirm={vi.fn()}
        onBack={vi.fn()}
      />,
    );

    expect(within(openClip(1)).getByRole("status")).toHaveTextContent(/shorter than your 10s minimum/i);
  });

  it("Back leaves without confirming", () => {
    const { onConfirm, onBack } = renderEditor();
    fireEvent.click(screen.getByRole("button", { name: /^back$/i }));
    expect(onBack).toHaveBeenCalledOnce();
    expect(onConfirm).not.toHaveBeenCalled();
  });
});

// --- SUB-SECOND PRECISION (V54 A5) -----------------------------------------------------------
//
// The detector proposes cuts where the black frame actually is (12_345ms), but the editor renders
// mm:ss and `formatMmSs` FLOORS. Parsing that text back unconditionally moved EVERY boundary by up
// to 999ms the moment a proposal was opened — so merely LOOKING at a reel rewrote its cuts, and
// confirming committed the damage. These pin that an untouched boundary survives the round trip.
describe("SplitReviewEditor — sub-second cuts", () => {
  const subSecond: SplitReviewProposalDTO = {
    id: "sp-sub",
    clipHash: "comp-hash",
    createdAt: "2026-07-25T20:00:00Z",
    checkedLanguages: [],
    currentLanguages: [],
    segments: [
      seg({ index: 0, startMs: 1_500, endMs: 30_499, name: "First ad" }),
      seg({ index: 1, startMs: 30_499, endMs: 61_750, name: "Second ad" }),
    ],
  };

  it("confirms the ORIGINAL milliseconds when no boundary was edited", () => {
    const onConfirm = vi.fn();
    renderUi(<SplitReviewEditor proposal={subSecond} onConfirm={onConfirm} onBack={vi.fn()} />);

    fireEvent.click(screen.getByRole("button", { name: /keep clips/i }));

    expect(onConfirm).toHaveBeenCalledTimes(1);
    const wire = onConfirm.mock.calls[0]?.[0] as SplitSegment[];
    // ⚠ Exact values, not "roughly". Flooring is what this test exists to catch, and 1_500 -> 1_000
    // is exactly the kind of drift that reads as harmless until every cut in a 235-segment reel
    // has moved.
    expect(wire[0]?.startMs).toBe(1_500);
    expect(wire[0]?.endMs).toBe(30_499);
    expect(wire[1]?.startMs).toBe(30_499);
    expect(wire[1]?.endMs).toBe(61_750);
  });

  it("takes the typed value when a boundary IS edited", () => {
    const onConfirm = vi.fn();
    renderUi(<SplitReviewEditor proposal={subSecond} onConfirm={onConfirm} onBack={vi.fn()} />);

    // The operator retypes the first segment's end. mm:ss is the precision they were offered, so
    // whole seconds is what they meant — the fix must not "helpfully" keep the old milliseconds.
    const end = within(openClip(1)).getByLabelText(/end/i);
    if (!end) throw new Error("no end-time input rendered");
    fireEvent.change(end, { target: { value: "00:25" } });
    confirmed(onConfirm);

    const wire = onConfirm.mock.calls[0]?.[0] as SplitSegment[];
    expect(wire[0]?.endMs).toBe(25_000);
    // …and the boundary they did NOT touch still keeps its sub-second value.
    expect(wire[0]?.startMs).toBe(1_500);
  });

  // --- the one Sheet-owned preview (§10 V70) -----------------------------------------------

  // ⚠ Two expanded previews are two audio streams talking over each other, and a per-row
  // `useState` would let all 52 open — 52 range requests against one 20-minute file.
  it("keeps at most one preview mounted while traversing the reel", async () => {
    renderUi(<SplitReviewEditor proposal={proposal} onConfirm={vi.fn()} onBack={vi.fn()} />);

    await userEvent.click(screen.getByRole("button", { name: /open clip .*#1.*first ad/i }));
    expect(document.body.querySelectorAll("video")).toHaveLength(1);
    const firstPlayer = document.body.querySelector("video");

    await userEvent.click(screen.getByRole("button", { name: "Next clip" }));

    expect(document.body.querySelectorAll("video")).toHaveLength(1);
    expect(firstPlayer).not.toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: "Second ad" })).toBeInTheDocument();
  });

  it("keeps the selected clip's controls distinct inside the sheet", () => {
    renderEditor();
    const third = openClip(3);

    // Each of these must still resolve to exactly one control.
    expect(within(third).getByText(/^details$/i)).toBeInTheDocument();
    expect(within(third).getByRole("button", { name: /^remove$/i })).toBeInTheDocument();
    expect(third.querySelectorAll("video")).toHaveLength(1);
  });
});
