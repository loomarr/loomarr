import { render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { TuningOverlay } from "./tuning-overlay";

vi.mock("@/components/loomarr/shell/tuner-loader", () => ({
  TunerLoader: () => <div data-testid="loader" />,
}));

const channel = { name: "Late Movies", number: 4 };

describe("TuningOverlay", () => {
  it("puts the tuned channel's still under the loader", () => {
    const { container, getByTestId } = render(<TuningOverlay channel={channel} stillURL="/still.jpg" />);

    const still = container.querySelector("img");
    expect(still?.getAttribute("src")).toBe("/still.jpg");
    expect(still?.nextElementSibling).toBe(getByTestId("loader"));
  });

  it("draws the loader alone without a still", () => {
    const { container, getByTestId } = render(<TuningOverlay channel={channel} />);

    expect(container.querySelector("img")).toBeNull();
    expect(getByTestId("loader")).toBeTruthy();
  });
});
