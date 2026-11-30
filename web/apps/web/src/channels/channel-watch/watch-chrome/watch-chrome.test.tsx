import type { PlayerChrome } from "@loomarr/ui/watching";
import { render } from "@testing-library/react";
import type { ComponentProps } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { WatchChrome } from "./watch-chrome";
import type { WatchChromeProps } from "./watch-chrome.type";

const drawn = vi.hoisted(() => ({ props: undefined as unknown }));
vi.mock("@loomarr/ui/watching", () => ({
  PlayerChrome: (props: unknown) => {
    drawn.props = props;
    return null;
  },
  PlayerDetailsPanel: () => null,
  PlayerVolume: () => null,
}));

const chrome = {
  controlsShown: true,
  muted: true,
  setMuted: vi.fn(),
} as unknown as WatchChromeProps["chrome"];

const props: WatchChromeProps = {
  captions: undefined,
  chrome,
  chromeData: { band: {}, segments: [], window: {} } as unknown as WatchChromeProps["chromeData"],
  detailRows: [],
  detailsOpen: false,
  hasAirings: true,
  ident: false,
  inMenu: false,
  last: undefined,
  onCloseDetails: vi.fn(),
  onCopyDetails: vi.fn(),
  onLeave: vi.fn(),
  onPhone: false,
  onToggleVolume: vi.fn(),
  opened: "opened",
  player: {
    canSurf: false,
    liveTransport: { state: {} },
    step: vi.fn(),
  } as unknown as WatchChromeProps["player"],
  readout: undefined,
  sheet: undefined,
  signature: false,
  startedMuted: true,
  subtitlesOn: false,
  surf: undefined,
  toggleSheet: vi.fn(),
  touch: false,
  viewerTimeMs: 1,
  volumeOpen: false,
  volumeShown: false,
  watermark: undefined,
};

const draw = (overrides: Partial<WatchChromeProps> = {}) => {
  render(<WatchChrome {...props} {...overrides} />);
  return drawn.props as ComponentProps<typeof PlayerChrome>;
};

beforeEach(() => vi.mocked(chrome.setMuted).mockClear());

describe("WatchChrome", () => {
  it("gives a pointer the film strip, the volume key and the sheet slot", () => {
    const shown = draw();

    expect(shown.density).toBe("pointer");
    expect(shown.keys.volume).toBeDefined();
    expect(shown.schedule).toBeDefined();
    expect(shown.sheet).toBe("opened");
    expect(shown.menu).toBeUndefined();
    expect(shown.visible).toBe(true);

    shown.unmute?.();
    expect(chrome.setMuted).toHaveBeenCalledWith(false);
  });

  it("drops the pointer-only controls for a finger", () => {
    const shown = draw({ touch: true });

    expect(shown.density).toBe("touch");
    expect(shown.keys.volume).toBeUndefined();
    expect(shown.schedule).toBeUndefined();
  });

  it("puts what is open in the menu when it belongs there, and hides the band for the signature", () => {
    const shown = draw({ inMenu: true, signature: true });

    expect(shown.menu).toBe("opened");
    expect(shown.sheet).toBeUndefined();
    expect(shown.visible).toBe(false);
  });
});
