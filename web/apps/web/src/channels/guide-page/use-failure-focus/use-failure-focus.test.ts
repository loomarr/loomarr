import { renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { useFailureFocus } from "./use-failure-focus";

const recover = (gridDrawn: boolean) => {
  const hook = renderHook(({ failed }) => useFailureFocus(failed, gridDrawn), {
    initialProps: { failed: true },
  });
  hook.rerender({ failed: false });
  return hook.result;
};

describe("useFailureFocus", () => {
  afterEach(() => document.body.replaceChildren());

  it("asks the grid to take focus once the failure clears", () => {
    expect(recover(true).current).toBe(1);
  });

  it("focuses the main region when no grid is drawn", () => {
    const main = document.createElement("main");
    main.id = "main-content";
    main.tabIndex = -1;
    document.body.append(main);
    expect(recover(false).current).toBe(0);
    expect(document.activeElement).toBe(main);
  });

  it("leaves focus the viewer moved elsewhere", () => {
    const button = document.createElement("button");
    document.body.append(button);
    button.focus();
    expect(recover(true).current).toBe(0);
    expect(document.activeElement).toBe(button);
  });
});
