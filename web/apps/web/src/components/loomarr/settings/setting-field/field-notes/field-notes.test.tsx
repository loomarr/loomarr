import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { FieldNotes } from "./field-notes";

describe("FieldNotes", () => {
  it("shows the summary and announces why the field is unavailable", () => {
    renderUi(<FieldNotes id="s" doc="What it does." disabledReason="Needs a server." />);
    expect(screen.getByText("What it does.")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Needs a server.");
  });
});
