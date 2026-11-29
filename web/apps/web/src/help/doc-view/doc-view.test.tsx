import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { DocView } from "./doc-view";

describe("DocView links", () => {
  it("routes an internal cross-page link through onNavigate (§13)", async () => {
    const onNavigate = vi.fn();
    renderUi(
      <DocView markdown="See the [approval](concepts#approval-the-one-gate) gate." onNavigate={onNavigate} />,
    );

    // Internal links render as buttons, not raw anchors — a raw href would resolve
    // relative to the current path and break.
    await userEvent.click(screen.getByRole("button", { name: /approval/i }));
    expect(onNavigate).toHaveBeenCalledWith("concepts", "approval-the-one-gate");
  });

  it("opens an external link in a new tab, not through the router", () => {
    renderUi(<DocView markdown="Get a [TMDB key](https://www.themoviedb.org)." onNavigate={vi.fn()} />);
    const link = screen.getByRole("link", { name: /tmdb key/i });
    expect(link).toHaveAttribute("href", "https://www.themoviedb.org");
    expect(link).toHaveAttribute("target", "_blank");
  });

  it("renders headings with stable ids so deep-links land (§13 anchor contract)", () => {
    renderUi(<DocView markdown={"## Media server\n\ntext"} />);
    // The id is the slug the API's docHref points at.
    expect(document.getElementById("media-server")).not.toBeNull();
  });
});

describe("DocView HTML comments", () => {
  // An editor note in `<!-- -->` is invisible on GitHub and the docs site; Help must not print it.
  it("does not render a comment block as body text", () => {
    renderUi(
      <DocView markdown={"# Page\n\nBefore.\n\n<!--\nEDITOR NOTE: not for readers.\n-->\n\nAfter."} />,
    );
    expect(screen.getByText("Before.")).toBeInTheDocument();
    expect(screen.getByText("After.")).toBeInTheDocument();
    expect(screen.queryByText(/EDITOR NOTE/)).not.toBeInTheDocument();
    expect(document.body).not.toHaveTextContent("<!--");
  });

  it("does not render an inline comment as text", () => {
    renderUi(<DocView markdown="Keep <!-- hidden note --> going." />);
    expect(document.body).not.toHaveTextContent("hidden note");
    expect(screen.getByText(/Keep/)).toHaveTextContent("Keep going.");
  });
});

describe("DocView images", () => {
  it("shows a page's diagram as an <img> from the binary, not the repo path", () => {
    renderUi(<DocView markdown="![How it flows](../diagrams/generated/architecture.svg)" />);
    const img = screen.getByRole("img", { name: "How it flows" });
    expect(img.tagName).toBe("IMG");
    expect(img).toHaveAttribute("src", "/v1/docs/diagrams/architecture.svg");
  });

  it("shows a page's screenshot as an <img> from the binary, not the repo path", () => {
    renderUi(<DocView markdown="![The guide](../images/screenshots/guide-dark.webp)" />);
    expect(screen.getByRole("img", { name: "The guide" })).toHaveAttribute(
      "src",
      "/v1/docs/screenshots/guide-dark.webp",
    );
  });

  it("never fetches any other image: Help works air-gapped", () => {
    renderUi(<DocView markdown="![A remote picture](https://example.com/x.png)" />);
    expect(screen.queryByRole("img")).toBeNull();
    expect(screen.getByText("A remote picture")).toBeInTheDocument();
  });

  it("never renders inline SVG from the Markdown", () => {
    const { container } = renderUi(<DocView markdown={"<svg><script>alert(1)</script></svg>\n\ntext"} />);
    expect(container.querySelector("svg, script")).toBeNull();
  });
});
