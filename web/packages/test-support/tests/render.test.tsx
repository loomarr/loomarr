// @vitest-environment jsdom

import { Text } from "@loomarr/design-system";
import type { PropsWithChildren } from "react";
import { afterEach, describe, expect, it } from "vitest";

import { declarationsOfElement } from "../css";
import { cleanup, renderUi, screen } from "../index";

afterEach(cleanup);

describe("renderUi", () => {
  it("mounts the node under the Loomarr theme, and keeps it across a rerender", () => {
    const { rerender } = renderUi(<Text textRole="body">first</Text>);
    expect(declarationsOfElement(screen.getByText("first"))).toContain("color:");

    rerender(<Text textRole="body">second</Text>);
    expect(declarationsOfElement(screen.getByText("second"))).toContain("color:");
    expect(screen.queryByText("first")).toBeNull();
  });

  it("applies the theme the caller asks for", () => {
    renderUi(<Text textRole="body">lit</Text>, { theme: "light" });
    expect(screen.getByText("lit").closest(".t_light")).not.toBeNull();
  });

  it("puts a caller's wrapper inside the provider, and keeps it across a rerender", () => {
    const wrapper = ({ children }: PropsWithChildren) => (
      <section aria-label="wrapped">
        <Text textRole="body">frame</Text>
        {children}
      </section>
    );
    const { rerender } = renderUi(<Text textRole="body">first</Text>, { theme: "light", wrapper });
    expect(screen.getByRole("region", { name: "wrapped" }).closest(".t_light")).not.toBeNull();
    expect(declarationsOfElement(screen.getByText("frame"))).toContain("color:");

    rerender(<Text textRole="body">second</Text>);
    expect(screen.getByRole("region", { name: "wrapped" }).textContent).toBe("framesecond");
  });

  it("passes Testing Library's options through", () => {
    const container = document.body.appendChild(document.createElement("aside"));
    const result = renderUi(<Text textRole="body">placed</Text>, { container });
    expect(result.container).toBe(container);
    expect(container.textContent).toBe("placed");
    cleanup();
    container.remove();
  });

  it("is unmounted by cleanup", () => {
    renderUi(<Text textRole="body">gone</Text>);
    cleanup();
    expect(screen.queryByText("gone")).toBeNull();
  });
});
