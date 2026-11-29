import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ReviewNotices } from "./review-notices";

const quiet = {
  revising: false,
  findingMore: false,
  revisionError: undefined,
  expansionAdded: undefined,
  partialTheme: false,
};

describe("ReviewNotices", () => {
  it("says nothing when nothing is happening", () => {
    renderUi(<ReviewNotices {...quiet} />);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("holds a failure back while a new revision runs", () => {
    renderUi(<ReviewNotices {...quiet} revising revisionError="boom" />);
    expect(screen.getByRole("status")).toHaveTextContent("Updating suggestions…");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("reports an expansion that found nothing new", () => {
    renderUi(<ReviewNotices {...quiet} expansionAdded={0} />);
    expect(screen.getByRole("status")).toHaveTextContent("didn’t find any new strong matches");
  });
});
