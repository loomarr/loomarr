import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { RouterHarness } from "@/test/story-utils";
import { ConnectionBlock } from "./connection-block";

// The Disclosure keeps the body mounted even when collapsed, so open/closed is asserted via
// aria-expanded and the `hidden` state of the panel the header controls. A failing block's
// "Fix" is a routed Link, so the tree renders inside RouterHarness (which mounts async — hence
// findBy* on first query).
const withRouter = (ui: ReactElement) => renderUi(<RouterHarness content={ui} initialPath="/settings" />);

const panelOf = (header: HTMLElement) => document.getElementById(header.getAttribute("aria-controls") ?? "");

const bodyText = "the connection fields";

describe("ConnectionBlock", () => {
  it("is controlled: header toggles via onToggle, open drives the reveal", async () => {
    const user = userEvent.setup();
    const onToggle = vi.fn();
    const { rerender } = withRouter(
      <ConnectionBlock title="Media server" open={false} onToggle={onToggle}>
        <p>{bodyText}</p>
      </ConnectionBlock>,
    );

    const header = await screen.findByRole("button", { name: /media server/i });
    expect(header).toHaveAttribute("aria-expanded", "false");
    expect(panelOf(header)).toHaveAttribute("hidden", "until-found");

    await user.click(header);
    expect(onToggle).toHaveBeenCalledOnce();

    // Controlled — clicking doesn't open it; the parent flipping `open` does.
    rerender(
      <RouterHarness
        content={
          <ConnectionBlock title="Media server" open onToggle={onToggle}>
            <p>{bodyText}</p>
          </ConnectionBlock>
        }
        initialPath="/settings"
      />,
    );
    const opened = await screen.findByRole("button", { name: /media server/i });
    expect(opened).toHaveAttribute("aria-expanded", "true");
    expect(panelOf(opened)).not.toHaveAttribute("hidden");
    expect(panelOf(opened)).toContainElement(screen.getByText(bodyText));
  });

  // ⚠ THE BUG V50d FIXED, and it is asserted here because nothing else can see it: this component
  // has no story, so the visual suite's axe sweep never renders it.
  //
  // The hand-rolled reveal closed with `grid-template-rows: 0fr` + `overflow:hidden` — zero height
  // but NOT `display:none` — so the collapsed body stayed in the accessibility tree and stayed
  // FOCUSABLE. This block's body holds a "Test connection" button and a "Fix" link into Help, so a
  // keyboard user tabbing the wizard reached both while the section was visibly shut.
  //
  // `hidden="until-found"` is the whole fix: out of the a11y tree, still mounted (nothing loses
  // state), still reachable by the browser's find-in-page.
  it("keeps a collapsed body out of the accessibility tree, not merely clipped", async () => {
    withRouter(
      <ConnectionBlock
        title="Media server"
        open={false}
        onToggle={() => {}}
        action={<button type="button">Test connection</button>}
      >
        <p>{bodyText}</p>
      </ConnectionBlock>,
    );

    const panel = panelOf(await screen.findByRole("button", { name: /media server/i }));
    expect(panel).toHaveAttribute("hidden", "until-found");
    expect(panel).toContainElement(screen.getByText(bodyText));
    // Still MOUNTED — the fix must not unmount the body, or a half-filled connection form would
    // lose its state every time the block collapsed.
    expect(panel).toBeInTheDocument();
    // And the action inside it is no longer reachable as a control: only the header button is.
    expect(screen.queryByRole("button", { name: /test connection/i })).toBeNull();
  });

  it("shows a failing verdict inline with a Fix link into the Help center", async () => {
    withRouter(
      <ConnectionBlock
        title="Media server"
        open
        onToggle={() => {}}
        verdict={{ ok: false, hint: "status 401" }}
        docHref="troubleshooting#media-server"
      >
        <p>{bodyText}</p>
      </ConnectionBlock>,
    );

    expect(await screen.findByRole("status")).toHaveTextContent("status 401");
    const fix = screen.getByRole("link", { name: /fix/i });
    // parseDocHref turns "troubleshooting#media-server" into /help?page=…&section=… — the
    // href must be an absolute app route, never a raw fragment that 404s under /settings.
    expect(fix.getAttribute("href")).toMatch(/^\/help\?/);
  });

  it("shows an optional service that is not set up without a red cross or Fix link", async () => {
    withRouter(
      <ConnectionBlock
        title="TMDB"
        optional
        open
        onToggle={() => {}}
        verdict={{ ok: false, notSetUp: true, hint: "set your TMDB API key" }}
        docHref="troubleshooting#tmdb"
      >
        <p>{bodyText}</p>
      </ConnectionBlock>,
    );
    const status = await screen.findByRole("status");
    expect(status).toHaveTextContent("set your TMDB API key");
    expect(status).not.toHaveClass("text-onair-300");
    expect(screen.queryByRole("link", { name: /fix/i })).not.toBeInTheDocument();
  });

  it("shows a passing verdict as 'Connection OK' and no Fix link", async () => {
    withRouter(
      <ConnectionBlock title="TMDB" open onToggle={() => {}} verdict={{ ok: true }}>
        <p>{bodyText}</p>
      </ConnectionBlock>,
    );

    expect(await screen.findByRole("status")).toHaveTextContent(/connection ok/i);
    expect(screen.queryByRole("link", { name: /fix/i })).toBeNull();
  });

  it("marks an optional connection in the header", async () => {
    withRouter(
      <ConnectionBlock title="Requester (Seerr)" optional open onToggle={() => {}}>
        <p>{bodyText}</p>
      </ConnectionBlock>,
    );
    expect(await screen.findByRole("button", { name: /requester/i })).toHaveTextContent(/optional/);
  });

  // The v2 mock's `bk.summary`. It exists so a COLLAPSED block still says where it stands:
  // the status dot cannot separate "failed" from "never tested" for anyone who does not read
  // colour, and the full hint only renders in the open body.
  it.each([
    ["not tested yet", {}],
    ["OK", { verdict: { ok: true } }],
    ["Needs attention", { verdict: { ok: false } }],
    // #2781: an optional service nobody set up is neutral, not failing…
    ["Not set up", { optional: true, verdict: { ok: false, notSetUp: true } }],
    // …but a required one is still red, and a set-up optional failure still needs attention.
    ["Needs attention", { verdict: { ok: false, notSetUp: true } }],
    ["Needs attention", { optional: true, verdict: { ok: false } }],
    // testing wins over the standing verdict — a probe in flight is the newer truth.
    ["testing…", { verdict: { ok: true }, testing: true }],
  ])("summarises the connection as %s in the header", async (expected, props) => {
    withRouter(
      <ConnectionBlock title="Tunarr" open={false} onToggle={() => {}} {...props}>
        <p>{bodyText}</p>
      </ConnectionBlock>,
    );
    expect(await screen.findByRole("button", { name: /tunarr/i })).toHaveTextContent(expected);
  });

  // The summary is DERIVED, never sent: `SetupCheck` is {name, ok, hint, docHref} and gains
  // no `summary` field. A hint is diagnosis and belongs in the body; the header line is the
  // one-word standing. Asserting they differ is what stops the hint being hoisted up here.
  it("keeps the header summary distinct from the body's hint", async () => {
    withRouter(
      <ConnectionBlock
        title="Tunarr"
        open
        onToggle={() => {}}
        verdict={{ ok: false, hint: "dial tcp 127.0.0.1:8000: connection refused" }}
      >
        <p>{bodyText}</p>
      </ConnectionBlock>,
    );

    expect(await screen.findByRole("button", { name: /tunarr/i })).toHaveTextContent("Needs attention");
    expect(screen.getByRole("status")).toHaveTextContent(/connection refused/i);
  });
});
