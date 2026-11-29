import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { StoredSecret } from "./stored-secret";

describe("StoredSecret", () => {
  it("shows the masked tail and offers replacement", async () => {
    const onReplace = vi.fn();
    renderUi(<StoredSecret preview="••••ab12" onReplace={onReplace} />);
    expect(screen.getByText("••••ab12")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Replace" }));
    expect(onReplace).toHaveBeenCalled();
  });
});
