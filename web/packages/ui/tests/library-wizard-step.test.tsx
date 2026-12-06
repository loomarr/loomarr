// @vitest-environment jsdom

import { renderUi } from "@loomarr/test-support";
import { act } from "react";
import { describe, expect, it, vi } from "vitest";

import { type LibraryFolder, LibraryWizardStep, type LibraryWizardStepProps } from "../index";

// The tests call React's `act` themselves, outside Testing Library's own calls.
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

type El = { click(): void; textContent: string | null };
type Host = {
  querySelectorAll(s: string): ArrayLike<El>;
  textContent: string | null;
};

const TV: LibraryFolder = {
  path: "/media/tv",
  inUse: false,
  readable: true,
  checkedAt: "2026-11-02T11:48:00Z",
  addedByHand: false,
  foundIn: [{ authority: "sonarr", path: "/tv" }],
};

const render = (overrides: Partial<LibraryWizardStepProps>) => {
  const props: LibraryWizardStepProps = {
    folders: [TV],
    pathMap: [
      { authority: "emby", authorityPath: "/data/tv", localPath: "/media/tv", byHand: false },
      { authority: "sonarr", authorityPath: "/tv", localPath: "/media/tv", byHand: false },
    ],
    scan: { enabled: true, step: "idle", stepNumber: 0, done: 0, total: 0, paused: false, quiet: false },
    checking: false,
    onCheckAgain: vi.fn(),
    onUseFolder: vi.fn(),
    onAddFolder: vi.fn(async () => undefined),
    now: Date.parse("2026-11-02T12:00:00Z"),
    ...overrides,
  };
  const view = renderUi(<LibraryWizardStep {...props} />);
  const host = view.container as unknown as Host;
  const button = (name: string) => {
    const hit = Array.from(host.querySelectorAll('[role="button"], button')).find(
      (n) => n.textContent?.trim() === name,
    );
    if (!hit) throw new Error(`missing button: ${name}`);
    return hit;
  };
  const cleanup = () => view.unmount();
  return { host, props, button, cleanup };
};

describe("LibraryWizardStep", () => {
  it("says where the folders were found, and uses one", () => {
    const { host, props, button, cleanup } = render({});
    expect(host.textContent).toContain(
      "We found these through Emby and Sonarr. Pick the ones that hold your library.",
    );
    expect(host.textContent).toContain("Make them available to Loomarr");
    act(() => button("Use this folder").click());
    expect(props.onUseFolder).toHaveBeenCalledWith("/media/tv", true);
    cleanup();
  });

  it("shows the import going once a folder is in use, and doesn't hold the step for it", () => {
    const { host, cleanup } = render({
      folders: [{ ...TV, inUse: true }],
      scan: {
        enabled: true,
        step: "reading",
        stepNumber: 2,
        done: 25,
        total: 100,
        current: "Night Ferry S02E03.mkv",
        paused: false,
        quiet: false,
      },
    });
    expect(host.textContent).toContain("Adding your media");
    // The same block as Settings → Library.
    expect(host.textContent).toContain("Step 2 of 3 · Reading each file · 25 of 100");
    expect(host.textContent).toContain("Working out how long this takes…");
    expect(host.textContent).toContain("Night Ferry S02E03.mkv");
    expect(host.querySelectorAll('[data-testid="library-twirl"]').length).toBe(1);
    expect(host.textContent).toContain("You can carry on while it adds them.");
    expect(host.textContent).not.toContain("Make them available to Loomarr");
    cleanup();
  });

  it("checks the folders again, and says when it just did", () => {
    const { host, props, button, cleanup } = render({ checkedJustNow: true });
    act(() => button("Check again").click());
    expect(props.onCheckAgain).toHaveBeenCalled();
    expect(host.textContent).toContain("Checked just now");
    cleanup();
  });

  it("asks for a folder when none was found", () => {
    const { host, button, cleanup } = render({ folders: [], pathMap: [] });
    expect(host.textContent).toContain("Loomarr didn't find any folders yet.");
    expect(button("Add a folder")).toBeTruthy();
    cleanup();
  });
});
