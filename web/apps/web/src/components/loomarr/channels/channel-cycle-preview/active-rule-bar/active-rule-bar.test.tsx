import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ActiveRuleBar } from "./active-rule-bar";

describe("ActiveRuleBar", () => {
  it("names the winning rule and the rolling horizon", () => {
    renderUi(
      <ActiveRuleBar activeRule={{ matched: true, label: "Weekend", priority: 5 }} windowMs={172_800_000} />,
    );
    expect(screen.getByText("Weekend")).toBeInTheDocument();
    expect(screen.getByText("(priority 5)")).toBeInTheDocument();
    expect(screen.getByText("Showing ~2 days")).toBeInTheDocument();
  });

  it("says the base policy applies when no rule matches", () => {
    renderUi(<ActiveRuleBar activeRule={{ matched: false, label: "", priority: 0 }} windowMs={0} />);
    expect(screen.getByText("No rule active: base policy")).toBeInTheDocument();
    expect(screen.getByText("Whole run, no rolling window")).toBeInTheDocument();
  });
});
