import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { AuditLine } from "./audit-line";

const props = { updatedAt: "2020-01-01T00:00:00Z", shown: true, spansRow: false };

describe("AuditLine", () => {
  it("names the author, or you for the caller's own change", () => {
    const { rerender } = renderUi(<AuditLine {...props} updatedBy="Sam" />);
    expect(screen.getByText(/^Changed by Sam, /)).toBeInTheDocument();
    rerender(<AuditLine {...props} updatedBy="Sam" updatedByYou />);
    expect(screen.getByText(/^Changed by you, /)).toBeInTheDocument();
  });
});
