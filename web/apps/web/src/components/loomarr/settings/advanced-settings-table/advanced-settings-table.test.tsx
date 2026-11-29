import type { SettingEntry } from "@loomarr/api";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { RouterHarness } from "@/test/story-utils";
import { AdvancedSettingsTable } from "./advanced-settings-table";

const entry = (over: Partial<SettingEntry> = {}): SettingEntry =>
  ({
    key: "library.url",
    owner: "settings.connections",
    group: "connections.media_server",
    kind: "url",
    value: "http://emby:8096",
    provenance: "db",
    secret: false,
    set: true,
    advanced: false,
    ...over,
  }) as SettingEntry;

const ENTRIES: SettingEntry[] = [
  entry(),
  entry({
    key: "job.workers",
    owner: "settings.advanced",
    group: "advanced",
    value: "2",
    provenance: "env",
    advanced: true,
  }),
  entry({
    key: "tunarr.url",
    group: "connections.tunarr",
    value: "http://tunarr:8000",
    provenance: "default",
  }),
  entry({
    key: "library.token",
    group: "connections.media_server",
    secret: true,
    value: "",
    preview: "…a1b2",
  }),
];

// Controlled component, so the harness owns the query the way the page does.
const Harness = ({ entries = ENTRIES }: { entries?: SettingEntry[] }) => {
  const [q, setQ] = useState("");
  const [values, setValues] = useState<Record<string, string>>({});
  return (
    <AdvancedSettingsTable
      entries={entries}
      query={q}
      onQueryChange={setQ}
      values={values}
      onEdit={(k, v) => setValues((prev) => ({ ...prev, [k]: v }))}
    />
  );
};

describe("AdvancedSettingsTable", () => {
  it("lists every key with its group and provenance", () => {
    renderUi(<Harness />);
    expect(screen.getByText("library.url")).toBeInTheDocument();
    expect(screen.getByText("SET VIA ENV")).toBeInTheDocument();
    expect(screen.getByText("4 of 4 shown")).toBeInTheDocument();
  });

  // The phase gate: search matches key AND group AND value. Three separate assertions because
  // each is a different way of already knowing what you want — the key from a config file, the
  // group from remembering roughly where it lives, the value when hunting for whichever
  // setting points at the wrong URL.
  it("matches on the key", async () => {
    renderUi(<Harness />);
    await userEvent.type(screen.getByLabelText("Search settings"), "job.workers");
    expect(screen.getByText("job.workers")).toBeInTheDocument();
    expect(screen.queryByText("library.url")).not.toBeInTheDocument();
  });

  // A key with no page but this one says so in words: never the server's group id, never a link
  // back to the page already open (#3411). A key with a page links there.
  it("names a key with no page of its own in words", () => {
    renderUi(<Harness />);
    expect(screen.getByText("Only here")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Advanced settings" })).not.toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: "Connections" }).length).toBeGreaterThan(0);
  });

  it("matches on the group", async () => {
    renderUi(<Harness />);
    await userEvent.type(screen.getByLabelText("Search settings"), "tunarr");
    expect(screen.getByText("tunarr.url")).toBeInTheDocument();
    expect(screen.queryByText("job.workers")).not.toBeInTheDocument();
  });

  it("matches on the value", async () => {
    renderUi(<Harness />);
    await userEvent.type(screen.getByLabelText("Search settings"), "emby:8096");
    expect(screen.getByText("library.url")).toBeInTheDocument();
    expect(screen.queryByText("tunarr.url")).not.toBeInTheDocument();
  });

  it("searches case-insensitively", async () => {
    renderUi(<Harness />);
    await userEvent.type(screen.getByLabelText("Search settings"), "JOB.WORKERS");
    expect(screen.getByText("job.workers")).toBeInTheDocument();
  });

  // The gate's second clause. ADV belongs on this surface especially: it is where someone lands
  // BECAUSE the key was not where they looked, and "it's advanced" is the answer.
  it("marks advanced keys, and only those", () => {
    renderUi(<Harness />);
    const chips = screen.getAllByText("ADV");
    expect(chips).toHaveLength(1);
    // The title sits on the badge that wraps the Text, so it reads on hover over the whole chip.
    expect(chips[0]?.closest("[title]")?.getAttribute("title")).toMatch(/advanced/i);
  });

  it("counts what the search narrowed to", async () => {
    renderUi(<Harness />);
    await userEvent.type(screen.getByLabelText("Search settings"), "connections");
    expect(screen.getByText("3 of 4 shown")).toBeInTheDocument();
  });

  // A query matching nothing must SAY so — otherwise it is indistinguishable from a page that
  // failed to load.
  it("says when nothing matched, naming the query", async () => {
    renderUi(<Harness />);
    await userEvent.type(screen.getByLabelText("Search settings"), "zzz");
    expect(screen.getByText(/No setting matches/)).toHaveTextContent("zzz");
    expect(screen.getByText("0 of 4 shown")).toBeInTheDocument();
  });

  // ⚠ A secret's VALUE never renders (§4). The masked preview is all there is — and an empty
  // cell would read as "unset" for a key that is very much set.
  it("shows a secret's masked preview, never its value", () => {
    renderUi(<Harness />);
    expect(screen.getByText("…a1b2")).toBeInTheDocument();
  });

  // An UNSET secret is enterable rather than a read-only "not set" line — this is the one
  // surface some keys have left, so refusing to accept a first value would strand them.
  // (A STORED secret still masks: the case above.)
  it("lets an unset secret be entered", () => {
    const { container } = renderUi(
      <Harness entries={[entry({ key: "tmdb.api_key", secret: true, set: false, value: "" })]} />,
    );
    // By the field's own id — the search box is a textbox too, so an unscoped role query
    // matches two.
    expect(container.querySelector("#setting-tmdb\\.api_key")).toBeEnabled();
  });

  // ⚠ An env-pinned key is locked HERE too. This table is the editor of last resort, which
  // makes it exactly where someone would try to work around the lock — and §3 says env wins.
  // Compact controls render no <label> of their own, so without an explicit association the
  // input is named only by `title` — axe rates that a SERIOUS violation (`label-title-only`)
  // and a screen-reader user hears an unnamed text box. The Key cell is the visible label; the
  // control points at it.
  it("names each control by its visible key cell", () => {
    const { container } = renderUi(<Harness entries={[entry({ key: "job.workers" })]} />);
    const input = container.querySelector("#setting-job\\.workers");
    expect(input).toHaveAttribute("aria-labelledby", "job.workers-label");
    expect(container.querySelector("#job\\.workers-label")).toHaveTextContent("job.workers");
  });

  it("locks an env-pinned key", () => {
    const { container } = renderUi(
      <Harness entries={[entry({ key: "job.workers", value: "2", provenance: "env" })]} />,
    );
    // Read-only, not disabled: the pinned value stays at full strength (#2759).
    expect(container.querySelector("#setting-job\\.workers")).toHaveAttribute("readonly");
  });

  it("links each owner to the workflow that owns it", () => {
    renderUi(<Harness entries={[entry()]} />);
    expect(screen.getByRole("link", { name: "Connections" })).toHaveAttribute(
      "href",
      "/settings/connections",
    );
  });

  it("routes the action-owned lineup model to its picker instead of offering free text", async () => {
    const model = entry({ key: "llm.model", group: "ai", value: "openai/gpt-4o-mini" });
    const { container } = renderUi(
      <RouterHarness
        initialPath="/settings"
        content={
          <AdvancedSettingsTable
            entries={[model]}
            query=""
            onQueryChange={vi.fn()}
            values={{}}
            onEdit={vi.fn()}
          />
        }
      />,
    );
    await screen.findByText("llm.model");
    expect(container.querySelector("#setting-llm\\.model")).not.toBeInTheDocument();
    expect(screen.getByText("openai/gpt-4o-mini")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Choose model" })).toHaveAttribute("href", "/settings/ai");
  });

  it("can clear a database value back to its default", async () => {
    const onClear = vi.fn();
    const dbEntry = entry();
    renderUi(
      <AdvancedSettingsTable
        entries={[dbEntry]}
        query=""
        onQueryChange={vi.fn()}
        values={{}}
        onEdit={vi.fn()}
        onClear={onClear}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "Use default" }));
    expect(onClear).toHaveBeenCalledWith(dbEntry);
  });
});
