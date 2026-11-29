import type { DiscoveredClip } from "@loomarr/api";
import { discoveredClips } from "@loomarr/fixtures";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { SourceSearch } from "./source-search";

const noop = () => {};
const base = {
  results: discoveredClips,
  query: "cereal",
  onQueryChange: noop,
  onSearch: noop,
  onQueue: noop,
};

describe("SourceSearch", () => {
  // The mock's row: `date · duration · quality`. Only `date` is free — the other two cost a
  // per-item metadata call — so this asserts they actually arrive rather than that a line renders.
  it("renders date, duration and quality for a fully-described result", () => {
    renderUi(<SourceSearch {...base} />);

    // 1989 · 10.8s · 720p — the year alone, not the full RFC3339 timestamp.
    expect(screen.getByText("1989 · 11s · 720p")).toBeInTheDocument();
  });

  // ⚠ The load-bearing one. Archive.org has not probed every item, so absent duration/height
  // must render as NOTHING — "0:00" or "0p" would claim the clip is empty or has no picture.
  //
  // Scoped to the ROW that knows only its date. A page-wide regex is what a first cut used, and
  // it matched "720p" and "11s" on the fully-described rows — passing or failing for reasons
  // having nothing to do with the property.
  it("omits duration and quality it does not know, rather than showing zero", () => {
    renderUi(<SourceSearch {...base} />);

    const row = screen.getByText("1980s cereal commercial compilation").closest("li");
    expect(row).not.toBeNull();
    // The meta line is the year and nothing else — no "0s", no "0p", no stray separator.
    expect(row?.textContent).toContain("2015");
    expect(row?.textContent).not.toMatch(/\b0s\b|\b0p\b|0:00/);
    expect(row?.textContent).not.toContain("2015 ·");
  });

  // A compilation runs to hours, where the clip formatter would read "183m 52s".
  it("reads long compilations in hours, not hundreds of minutes", () => {
    renderUi(<SourceSearch {...base} />);

    expect(screen.getByText(/3h 4m/)).toBeInTheDocument();
    expect(screen.queryByText(/183m/)).not.toBeInTheDocument();
  });

  // A row with no date at all still renders its other facts — every part is independently optional.
  it("renders a row that has no date", () => {
    renderUi(<SourceSearch {...base} />);

    const row = screen.getByText("Saturday Morning Block Vol. 7 (full block)").closest("li");
    expect(row).not.toBeNull();
    expect(row?.textContent).toContain("360p");
  });

  // ⚠ Searching downloads nothing; queueing is the only path that fetches. The footnote is a
  // behaviour claim, so it is asserted rather than left as decoration.
  it("explains when browsing becomes a download", () => {
    renderUi(<SourceSearch {...base} />);

    expect(screen.getByText(/searching doesn’t download anything/i)).toBeInTheDocument();
    expect(screen.getByText(/choose queue download/i)).toBeInTheDocument();
  });

  it("queues the clip that was clicked", async () => {
    const onQueue = vi.fn();
    renderUi(<SourceSearch {...base} onQueue={onQueue} />);

    await userEvent.click(screen.getByRole("button", { name: /Queue download: Crunchlings Cereal/ }));

    expect(onQueue).toHaveBeenCalledTimes(1);
    expect(onQueue.mock.calls[0]?.[0].id).toBe("crunchlings-1989");
  });

  it("previews the clip that was clicked without queueing it", async () => {
    const onPreview = vi.fn();
    const onQueue = vi.fn();
    renderUi(<SourceSearch {...base} onPreview={onPreview} onQueue={onQueue} />);

    await userEvent.click(screen.getByRole("button", { name: /Preview: Crunchlings Cereal/ }));

    expect(onPreview).toHaveBeenCalledTimes(1);
    expect(onPreview.mock.calls[0]?.[0].id).toBe("crunchlings-1989");
    expect(onQueue).not.toHaveBeenCalled();
  });

  // ⚠ Every row's button would otherwise be named "Queue download", so a screen-reader user
  // hears an undifferentiated list and cannot tell which one they are on.
  it("names what each queue button acts on", () => {
    renderUi(<SourceSearch {...base} />);

    const names = screen
      .getAllByRole("button", { name: /Queue download:/ })
      .map((b) => b.getAttribute("aria-label"));
    expect(new Set(names).size).toBe(names.length);
  });

  it("reports the durable post-download handoff instead of a permanent queued label", () => {
    renderUi(<SourceSearch {...base} queueStatus={{ "crunchlings-1989": "success" }} />);

    expect(screen.getByText("Added · being checked")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Queue download: Crunchlings Cereal/ }),
    ).not.toBeInTheDocument();
  });

  // Enter must run the search: needing the mouse for a search box is what makes a surface feel
  // broken, and it is a form precisely so this works.
  it("searches on Enter", async () => {
    const onSearch = vi.fn();
    renderUi(<SourceSearch {...base} onSearch={onSearch} />);

    await userEvent.type(screen.getByRole("textbox", { name: "Search this source" }), "{Enter}");

    expect(onSearch).toHaveBeenCalledTimes(1);
  });

  // ⚠ `total` is the FULL match count, not the page. Reporting results.length would tell an
  // operator a 3000-match search found 25 — and that number is what they judge it by.
  it("reports the full match count when the page is capped", () => {
    const results = Array.from(
      { length: 25 },
      (_, i): DiscoveredClip => ({
        ...(discoveredClips[0] as DiscoveredClip),
        id: `clip-${i}`,
        title: `Clip ${i}`,
      }),
    );
    renderUi(<SourceSearch {...base} results={results} total={3000} />);

    expect(screen.getByText("Showing 8 of 3000 matches")).toBeInTheDocument();
  });

  it("reveals a large result set progressively", async () => {
    const results = Array.from(
      { length: 20 },
      (_, i): DiscoveredClip => ({
        ...(discoveredClips[0] as DiscoveredClip),
        id: `clip-${i}`,
        title: `Clip ${i + 1}`,
      }),
    );
    renderUi(<SourceSearch {...base} results={results} total={20} />);

    expect(screen.getAllByRole("listitem")).toHaveLength(8);
    await userEvent.click(screen.getByRole("button", { name: "Show 8 more" }));
    expect(screen.getAllByRole("listitem")).toHaveLength(16);
    await userEvent.click(screen.getByRole("button", { name: "Show 4 more" }));
    expect(screen.getAllByRole("listitem")).toHaveLength(20);
    expect(screen.queryByRole("button", { name: /show .* more/i })).not.toBeInTheDocument();
  });

  it("does not search on a query too short to be useful", () => {
    renderUi(<SourceSearch {...base} query="a" />);

    expect(screen.getByRole("button", { name: /Search/ })).toBeDisabled();
  });

  // --- stats arriving late (V35) ---

  // ⚠ The reason this component reports visibility at all: a search omits duration and quality
  // because each one is a ~1.8s upstream call, so the caller fetches them for rows on screen.
  // jsdom has no IntersectionObserver, so this also covers the documented fallback.
  it("reports its rows so the caller can fetch their stats", () => {
    const onVisible = vi.fn();
    renderUi(<SourceSearch {...base} onVisible={onVisible} />);

    expect(onVisible).toHaveBeenCalled();
    const reported = onVisible.mock.calls.at(-1)?.[0];
    expect(reported).toEqual(expect.arrayContaining(discoveredClips.map((c) => c.id)));
  });

  it("watches each result row where the browser can observe visibility", () => {
    const observed: Array<string | undefined> = [];
    vi.stubGlobal(
      "IntersectionObserver",
      class {
        observe = (row: HTMLElement) => observed.push(row.dataset.clipId);
        disconnect = () => {};
      },
    );
    renderUi(<SourceSearch {...base} onVisible={vi.fn()} />);
    vi.unstubAllGlobals();

    expect(observed).toEqual(discoveredClips.slice(0, 8).map((c) => c.id));
  });

  // The whole point of the split: a row paints from the search, then gains its runtime.
  it("renders a runtime that arrived after the search", () => {
    const clip = discoveredClips[2] as DiscoveredClip; // the row that knows only its date
    renderUi(
      <SourceSearch {...base} results={[clip]} stats={{ [clip.id]: { durationMs: 45_000, height: 480 } }} />,
    );

    expect(screen.getByText("2015 · 45s · 480p")).toBeInTheDocument();
  });

  // ⚠ "checking…" is for a request IN FLIGHT. Once it answers, an unknown duration renders as
  // nothing — a permanent spinner promises a value that is never coming.
  it("says it is checking only while the request is in flight", () => {
    const clip = discoveredClips[2] as DiscoveredClip;
    const { rerender } = renderUi(<SourceSearch {...base} results={[clip]} loadingStats={[clip.id]} />);
    expect(screen.getByText(/checking…/)).toBeInTheDocument();

    // It answered, and knew nothing. The row must NOT keep saying "checking…".
    rerender(<SourceSearch {...base} results={[clip]} stats={{}} loadingStats={[]} />);
    expect(screen.queryByText(/checking…/)).not.toBeInTheDocument();
    // ⚠ Scoped to the row, and word-bounded: the TITLE contains "1980s", so a loose /0s/
    // matches it and the assertion fails for a reason having nothing to do with durations.
    // (Second time this exact regex bit — the fixture titles are full of years.)
    const row = screen.getByText("1980s cereal commercial compilation").closest("li");
    expect(row?.textContent).not.toMatch(/\b0s\b|0:00/);
  });

  // ⚠ A late 0 is still UNKNOWN. The server omits ids it could not answer for, but a client
  // must not render a zero it somehow receives as "0:00" either.
  it("does not render a zero runtime that arrives in stats", () => {
    const clip = discoveredClips[2] as DiscoveredClip;
    renderUi(<SourceSearch {...base} results={[clip]} stats={{ [clip.id]: { durationMs: 0, height: 0 } }} />);

    const row = screen.getByText("1980s cereal commercial compilation").closest("li");
    expect(row?.textContent).not.toMatch(/\b0s\b|\b0p\b|0:00/);
  });
});
