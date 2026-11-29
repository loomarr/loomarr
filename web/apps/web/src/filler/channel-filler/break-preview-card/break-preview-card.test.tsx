import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { RouterHarness } from "@/test/story-utils";
import { BreakPreviewCard } from "./break-preview-card";

const renderCard = (isPreviewing: boolean, hasError: boolean) =>
  renderUi(
    <RouterHarness
      content={
        <BreakPreviewCard
          preview={undefined}
          isPreviewing={isPreviewing}
          hasError={hasError}
          onPreviewClip={vi.fn()}
        />
      }
    />,
  );

describe("BreakPreviewCard", () => {
  it("says it is assembling while the first preview runs", async () => {
    renderCard(true, false);
    expect(await screen.findByText("Assembling preview…")).toBeInTheDocument();
  });

  it("offers the library when nothing matches", async () => {
    renderCard(false, false);
    expect(await screen.findByRole("link", { name: "browse your filler library" })).toBeInTheDocument();
  });

  it("surfaces a failure rather than an empty break", async () => {
    renderCard(false, true);
    expect(await screen.findByText(/Couldn't assemble a preview/)).toBeInTheDocument();
  });
});
