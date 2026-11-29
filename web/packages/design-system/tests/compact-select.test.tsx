// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { CompactSelect, type CompactSelectProps, LoomarrProvider } from "../index";

// The web CompactSelect is a native <select>. What it owes a browser user is pinned by driving it:
// choosing changes the value, a row's own label can name it, and its help and error wiring reach the
// control. The native adapter is the field select and is not exercised here.

afterEach(cleanup);

const ranges = [
  { label: "Last hour", value: "1h" },
  { label: "Last 6 hours", value: "6h" },
  { disabled: true, label: "Last week", value: "7d" },
] as const;

type Range = (typeof ranges)[number]["value"];

const Controlled = (props: Partial<CompactSelectProps<Range>>) => {
  const [value, setValue] = useState<Range>("1h");
  return (
    <CompactSelect label="Time range" onValueChange={setValue} options={ranges} value={value} {...props} />
  );
};

const renderSelect = (ui: React.ReactNode) => render(<LoomarrProvider>{ui}</LoomarrProvider>);

describe("CompactSelect (web)", () => {
  it("is named by its label and changes to the chosen option", async () => {
    renderSelect(<Controlled />);
    const select = screen.getByRole<HTMLSelectElement>("combobox", { name: "Time range" });

    await userEvent.selectOptions(select, "Last 6 hours");
    expect(select.value).toBe("6h");
    expect(screen.getByRole<HTMLOptionElement>("option", { name: "Last week" }).disabled).toBe(true);
  });

  it("takes its name from a row's own label and reads that row's help with it", () => {
    renderSelect(
      <>
        <span id="range-label">Keep logs for</span>
        <span id="range-help">Older lines are dropped.</span>
        <Controlled aria-describedby="range-help" aria-labelledby="range-label" invalid />
      </>,
    );
    const select = screen.getByRole("combobox", {
      name: "Keep logs for",
      description: "Older lines are dropped.",
    });

    expect(select.getAttribute("aria-invalid")).toBe("true");
  });

  it("cannot be changed while disabled", () => {
    renderSelect(<Controlled disabled />);
    expect(screen.getByRole<HTMLSelectElement>("combobox", { name: "Time range" }).disabled).toBe(true);
  });

  // A pinned value is real: locked like a disabled one, but never dimmed into a placeholder (#2759).
  it("locks a read-only value at full strength", () => {
    renderSelect(
      <>
        <Controlled readOnly />
        <CompactSelect disabled label="Off" onValueChange={() => {}} options={ranges} value="1h" />
      </>,
    );
    const locked = screen.getByRole<HTMLSelectElement>("combobox", { name: "Time range" });
    const off = screen.getByRole<HTMLSelectElement>("combobox", { name: "Off" });

    expect(locked.disabled).toBe(true);
    expect(locked.style.opacity).toBe("1");
    expect(off.style.opacity).not.toBe("1");
  });

  // Amber is focus: a select in error shows it while focused and its red again once it isn't.
  it("draws the amber focus border even while invalid", async () => {
    renderSelect(<Controlled invalid />);
    const select = screen.getByRole<HTMLSelectElement>("combobox", { name: "Time range" });
    expect(select.style.borderColor).toBe("var(--stateDanger)");

    await userEvent.tab();
    expect(document.activeElement).toBe(select);
    expect(select.style.borderColor).toBe("var(--actionFocus)");
    // The same amber band as every other control: an outline flush against the border.
    expect(select.style.outline).toBe("2px solid var(--actionFocus)");

    await userEvent.tab();
    expect(select.style.borderColor).toBe("var(--stateDanger)");
  });
});
