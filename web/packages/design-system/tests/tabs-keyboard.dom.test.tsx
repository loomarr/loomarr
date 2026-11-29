// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { LoomarrProvider, Tabs } from "../index";

afterEach(cleanup);

type Section = "all" | "movies" | "collections" | "shows";
// The disabled tab sits between two others, so stepping over it is visible in both directions.
const OPTIONS = [
  { label: "All", value: "all" },
  { label: "Movies", value: "movies" },
  { disabled: true, label: "Collections", value: "collections" },
  { label: "Shows", value: "shows" },
] as const;

const Sections = ({ initial, onChange }: { initial: Section; onChange: (value: Section) => void }) => {
  const [value, setValue] = useState<Section>(initial);
  return (
    <LoomarrProvider>
      <button type="button">Before</button>
      <Tabs
        appearance="underline"
        label="Library sections"
        onValueChange={(next) => {
          setValue(next);
          onChange(next);
        }}
        options={OPTIONS}
        value={value}
      />
      <button type="button">After</button>
    </LoomarrProvider>
  );
};

const setup = async (initial: Section = "all") => {
  const onChange = vi.fn();
  const user = userEvent.setup();
  render(<Sections initial={initial} onChange={onChange} />);
  // Tab past the button before the list, which lands inside it.
  await user.tab();
  await user.tab();
  return { onChange, user };
};

const tab = (name: string) => screen.getByRole("tab", { name });

const expectChosen = (name: string) => {
  expect(document.activeElement).toBe(tab(name));
  expect(tab(name).getAttribute("aria-selected")).toBe("true");
  expect(tab(name).getAttribute("tabindex")).toBe("0");
};

describe("Tabs, underline appearance, from the keyboard", () => {
  it("is entered and left at the selected tab, in both directions", async () => {
    const { user } = await setup("movies");
    expect(document.activeElement).toBe(tab("Movies"));
    await user.tab();
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "After" }));
    await user.tab({ shift: true });
    expect(document.activeElement).toBe(tab("Movies"));
    await user.tab({ shift: true });
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Before" }));
  });

  it.each([
    ["{ArrowRight}", "all", "Movies", "movies"],
    ["{ArrowRight}", "movies", "Shows", "shows"],
    ["{ArrowRight}", "shows", "All", "all"],
    ["{ArrowLeft}", "shows", "Movies", "movies"],
    ["{ArrowLeft}", "all", "Shows", "shows"],
    ["{Home}", "shows", "All", "all"],
    ["{End}", "all", "Shows", "shows"],
  ] as const)("%s from %s focuses and selects %s", async (key, initial, name, value) => {
    const { onChange, user } = await setup(initial);
    await user.keyboard(key);
    expect(onChange.mock.calls).toEqual([[value]]);
    expectChosen(name);
  });

  it("keeps the tab stop on the tab the keys reached", async () => {
    const { user } = await setup();
    await user.keyboard("{ArrowRight}{ArrowRight}");
    expectChosen("Shows");
    await user.tab();
    await user.tab({ shift: true });
    expect(document.activeElement).toBe(tab("Shows"));
  });

  it("leaves a modified arrow and the vertical arrows to the browser", async () => {
    const { onChange, user } = await setup("movies");
    await user.keyboard("{Alt>}{ArrowLeft}{/Alt}{Control>}{ArrowRight}{/Control}{Meta>}{ArrowLeft}{/Meta}");
    await user.keyboard("{ArrowUp}{ArrowDown}{Shift>}{ArrowRight}{/Shift}");
    expect(onChange).not.toHaveBeenCalled();
    expectChosen("Movies");
  });

  const fixed = (value: Section, options: Parameters<typeof Tabs>[0]["options"] = OPTIONS) => (
    <LoomarrProvider>
      <Tabs
        appearance="underline"
        label="Library sections"
        onValueChange={() => {}}
        options={options as typeof OPTIONS}
        value={value}
      />
    </LoomarrProvider>
  );

  it("keeps focus on the selected tab when the parent ignores the change", async () => {
    const user = userEvent.setup();
    render(fixed("all"));
    await user.tab();
    await user.keyboard("{ArrowRight}");
    expectChosen("All");
  });

  it("puts the tab stop on the first enabled tab when the selected one is disabled", () => {
    render(fixed("collections"));
    expect(screen.getAllByRole("tab").map((node) => node.getAttribute("tabindex"))).toEqual([
      "0",
      "-1",
      "-1",
      "-1",
    ]);
  });

  it("walks from the focused tab when that tab is disabled", async () => {
    const user = userEvent.setup();
    render(fixed("shows"));
    // A disabled tab still takes a script's focus; the next one along is the selected tab.
    tab("Collections").focus();
    await user.keyboard("{ArrowRight}");
    expect(document.activeElement).toBe(tab("Shows"));
  });
});
