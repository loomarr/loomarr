import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ClipPreviewDialog } from "./clip-preview-dialog";

describe("ClipPreviewDialog", () => {
  it("stays closed with no clip chosen", () => {
    renderUi(<ClipPreviewDialog clip={undefined} onClose={vi.fn()} />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});
