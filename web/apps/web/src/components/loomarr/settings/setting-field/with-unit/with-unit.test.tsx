import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { WithUnit } from "./with-unit";

describe("WithUnit", () => {
  it("shows the unit beside its control", () => {
    renderUi(
      <WithUnit unit="GiB">
        <button type="button">control</button>
      </WithUnit>,
    );
    expect(screen.getByRole("button", { name: "control" })).toBeInTheDocument();
    expect(screen.getByText("GiB")).toBeInTheDocument();
  });
});
