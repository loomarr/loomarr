// @vitest-environment jsdom

import { act, renderUi } from "@loomarr/test-support";
import { describe, expect, it, vi } from "vitest";

import { LibraryTitle, type LibraryTitleDetail, type LibraryTitleFile } from "../index";

const file = (
  name: string,
  state: LibraryTitleFile["state"],
  extra: Partial<LibraryTitleFile> = {},
): LibraryTitleFile => ({
  path: `/media/movies/Paper Kites (1996)/${name}.mkv`,
  size: 4_000_000_000,
  ready: true,
  subtitles: [],
  state,
  ...extra,
});

const UHD = { width: 3840, height: 1600, hdr: true };
const HD = { width: 1920, height: 800, hdr: false };

const movie = (files: LibraryTitleFile[], unplayable = 0): LibraryTitleDetail => ({
  kind: "movie",
  name: "Paper Kites",
  genres: [],
  files,
  unplayable,
  seasons: [],
  match: { by: "none" },
  detailsFrom: {},
  channels: [],
});

const render = (title: LibraryTitleDetail, member = false) => {
  const onRemoveExtra = vi.fn(() => Promise.resolve());
  const fix = {
    onUpdateDetails: () => Promise.resolve(),
    onCheckFiles: () => Promise.resolve(),
    onSearch: () => Promise.resolve([]),
    onLink: () => Promise.resolve(),
    onForget: () => Promise.resolve(),
    onRemoveExtra,
  };
  const { container: host, unmount } = renderUi(
    <LibraryTitle fix={member ? undefined : fix} onBack={() => {}} title={title} />,
  );
  const rows = () => Array.from(host.querySelectorAll('[role="listitem"]'), (n) => n.textContent ?? "");
  const removes = () =>
    Array.from(host.querySelectorAll<HTMLElement>('button, [role="button"]')).filter((n) =>
      n.textContent?.startsWith("Remove"),
    );
  const cleanup = () => unmount();
  return { cleanup, host, onRemoveExtra, removes, rows };
};

describe("a movie's Copies card", () => {
  it("lists each file by quality, size and what it is", () => {
    const { rows, cleanup } = render(
      movie([
        file("a", "plays", { picture: UHD }),
        file("b", "extra", { picture: HD }),
        file("c", "waiting", { picture: { width: 1280, height: 720, hdr: false } }),
        file("d", "reading", { ready: false }),
        file("e", "unplayable"),
      ]),
    );
    expect(rows()).toEqual([
      expect.stringMatching(/^4K copy.*GB.*Plays$/),
      expect.stringMatching(/^1080p copy.*Extra.*Remove the 1080p copy$/),
      expect.stringMatching(/^720p copy.*Waiting$/),
      expect.stringMatching(/^A copy[^']*Reading$/),
      expect.stringMatching(/^A copy that can't be played.*Can't be played$/),
    ]);
    cleanup();
  });

  it("offers Remove only on an extra copy, and removes that file", async () => {
    const extra = file("b", "extra", { picture: { width: 720, height: 480, hdr: false } });
    const { removes, onRemoveExtra, cleanup } = render(movie([file("a", "plays", { picture: UHD }), extra]));
    expect(removes().map((n) => n.textContent)).toEqual(["Remove the SD copy"]);
    await act(async () => removes()[0]?.click());
    expect(onRemoveExtra).toHaveBeenCalledWith(extra.path);
    cleanup();
  });

  it("tells two copies of one quality apart by size", () => {
    const { removes, cleanup } = render(
      movie([
        file("a", "plays", { picture: UHD }),
        file("b", "extra", { picture: HD }),
        file("c", "extra", { picture: HD, size: 2_000_000_000 }),
      ]),
    );
    const labels = removes().map((n) => n.getAttribute("aria-label"));
    expect(new Set(labels).size).toBe(2);
    cleanup();
  });

  it("tells two rows of one quality and size apart by the part of their names that differs", () => {
    const { rows, removes, cleanup } = render(
      movie([
        file("Coral Meridian (2022) - 720p", "plays", { picture: UHD }),
        file("Coral Meridian (2022) {tmdb-100019}", "extra", { picture: UHD }),
      ]),
    );
    expect(rows()[0]).toMatch(/GB- 720pPlays$/);
    expect(rows()[1]).toContain("GB{tmdb-100019}Extra");
    expect(rows().join(" ")).not.toMatch(/Coral|\.mkv|…/);
    expect(removes().map((n) => n.getAttribute("aria-label"))).toEqual(["Remove the 4K copy {tmdb-100019}"]);
    cleanup();
  });

  it("keeps a word for a name that is the start of another", () => {
    const { rows, removes, cleanup } = render(
      movie([
        file("Coral Meridian (2022) - 720p", "plays", { picture: UHD }),
        file("Coral Meridian (2022)", "extra", { picture: UHD }),
      ]),
    );
    expect(rows()[0]).toContain("GB(2022) - 720pPlays");
    expect(removes().map((n) => n.getAttribute("aria-label"))).toEqual(["Remove the 4K copy (2022)"]);
    cleanup();
  });

  it("shows the quality a name states falsely, though both names state it", () => {
    const { rows, removes, cleanup } = render(
      movie([
        file("Coral Meridian 720p North", "plays", { picture: UHD }),
        file("Coral Meridian 720p South", "extra", { picture: UHD }),
      ]),
    );
    expect(rows()[0]).toContain("GB720p NorthPlays");
    expect(removes().map((n) => n.getAttribute("aria-label"))).toEqual(["Remove the 4K copy 720p South"]);
    cleanup();
  });

  it("shows the stated quality on a row no other row reads like", () => {
    const { rows, cleanup } = render(
      movie([
        file("Coral Meridian (2022)", "plays", { picture: HD }),
        file("Coral Meridian (2022) 480p", "extra", { picture: UHD }),
      ]),
    );
    expect(rows()[0]).not.toContain("(2022)");
    expect(rows()[1]).toContain("480p");
    expect(rows()[1]).not.toContain("Coral");
    cleanup();
  });

  it("shows no file name where quality or size already sets the rows apart", () => {
    const { rows, cleanup } = render(
      movie([
        file("Coral Meridian", "plays", { picture: UHD }),
        file("Coral Meridian 2", "extra", { picture: HD }),
      ]),
    );
    expect(rows().join(" ")).not.toContain("Coral Meridian");
    cleanup();
  });

  it("names the folder where two rows that read alike have one file name", () => {
    const twin = (folder: string) =>
      file("Kites", "extra", { picture: HD, path: `/media/movies/${folder}/Kites.mkv` });
    const { removes, cleanup } = render(
      movie([file("a", "plays", { picture: UHD }), twin("One"), twin("Two")]),
    );
    expect(removes().map((n) => n.getAttribute("aria-label"))).toEqual([
      "Remove the 1080p copy Kites.mkv in One",
      "Remove the 1080p copy Kites.mkv in Two",
    ]);
    cleanup();
  });

  it("names two broken extras of one size by their file names", () => {
    const { removes, cleanup } = render(
      movie([file("a", "plays", { picture: UHD }), file("b", "extra"), file("c", "extra")]),
    );
    expect(removes().map((n) => n.getAttribute("aria-label"))).toEqual([
      "Remove the broken copy b",
      "Remove the broken copy c",
    ]);
    cleanup();
  });

  it("counts extras that nothing else tells apart", () => {
    const unread = (name: string) => file(name, "extra", { ready: false });
    const { removes, cleanup } = render(
      movie([file("a", "plays", { picture: UHD }), unread("b"), unread("c")]),
    );
    const labels = removes().map((n) => n.getAttribute("aria-label"));
    expect(labels).toEqual([
      expect.stringMatching(/^Remove the extra copy, .*GB, copy 1 of 2$/),
      expect.stringMatching(/^Remove the extra copy, .*GB, copy 2 of 2$/),
    ]);
    cleanup();
  });

  it("names an extra's part on its Remove", () => {
    const { removes, cleanup } = render(
      movie([
        file("p1", "plays", { picture: HD, part: 1 }),
        file("p2", "plays", { picture: HD, part: 2 }),
        file("x2", "extra", { picture: UHD, part: 2 }),
      ]),
    );
    expect(removes().map((n) => n.textContent)).toEqual(["Remove the 4K copy of part 2"]);
    cleanup();
  });

  it("still says the movie can't be played when one part is broken, though another part plays", () => {
    // The store counts a broken part with no copy in its place as unplayable.
    const { host, cleanup } = render(
      movie([file("p1", "plays", { picture: HD, part: 1 }), file("p2", "unplayable", { part: 2 })], 1),
    );
    expect(host.textContent).toContain("This movie can't be played");
    expect(host.textContent).toContain("Check files again");
    cleanup();
  });

  it("calls a broken extra beside a playing copy broken, not the movie", () => {
    // The store leaves a broken copy that another copy plays in place of out of the unplayable count.
    const { host, rows, removes, cleanup } = render(
      movie([file("a", "plays", { picture: HD }), file("b", "extra")], 0),
    );
    expect(rows()[1]).toContain("Extra · can't be played");
    expect(removes().map((n) => n.textContent)).toEqual(["Remove the broken copy"]);
    expect(host.textContent).not.toContain("This movie can't be played");
    expect(host.textContent).not.toContain("Check files again");
    cleanup();
  });

  it("says the movie can't be played only when no copy plays", () => {
    const { host, rows, removes, cleanup } = render(movie([file("a", "unplayable")], 1));
    expect(host.textContent).toContain("This movie can't be played");
    expect(host.textContent).toContain("Check files again");
    expect(rows()).toHaveLength(1);
    expect(removes()).toHaveLength(0);
    cleanup();
  });

  it("has no card for one good file, or for a member", () => {
    const one = render(movie([file("a", "plays", { picture: HD })]));
    expect(one.rows()).toHaveLength(0);
    one.cleanup();
    const member = render(movie([file("a", "plays"), file("b", "extra")]), true);
    expect(member.rows()).toHaveLength(0);
    expect(member.removes()).toHaveLength(0);
    member.cleanup();
  });
});
