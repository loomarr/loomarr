import { readdirSync, readFileSync } from "node:fs";
import { fileURLToPath, URL } from "node:url";
import { parse } from "@babel/parser";
import { useThemeName } from "@tamagui/core";
import type { ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";

import preview from "../../../.rnstorybook/preview";
import { useViewportInsets, type ViewportInsets } from "../index";

// The device's live insets, which only a native runtime can measure.
const device = vi.hoisted(() => ({ insets: { bottom: 21, left: 3, right: 5, top: 47 } }));
vi.mock("react-native-safe-area-context", async () => {
  const { createContext, createElement, useContext } = await import("react");
  const Insets = createContext({ bottom: 0, left: 0, right: 0, top: 0 });
  return {
    SafeAreaProvider: ({ children }: { children?: ReactNode }) =>
      createElement(Insets, { value: device.insets }, children),
    useSafeAreaInsets: () => useContext(Insets),
  };
});

// What a story sees when the workshop renders it under the given toolbar globals.
const renderStory = (globals: Record<string, unknown>) => {
  const seen: { insets?: ViewportInsets; theme?: string } = {};
  const Story = () => {
    seen.insets = useViewportInsets();
    seen.theme = useThemeName();
    return null;
  };
  const [decorate] = [preview.decorators].flat();
  if (!decorate) throw new Error("the workshop preview has no decorator");
  type Decorate = (story: typeof Story, context: { globals: Record<string, unknown> }) => ReactNode;
  renderToStaticMarkup((decorate as unknown as Decorate)(Story, { globals }));
  return seen;
};

describe("native Storybook theme contract", () => {
  it("defaults the on-device workshop to dark", () => {
    expect(preview.initialGlobals).toEqual({ theme: "dark" });
    expect(renderStory(preview.initialGlobals ?? {}).theme).toBe("dark");
  });

  it.each([
    ["light", "light"],
    ["dark", "dark"],
    [undefined, "dark"],
  ])("renders the %s theme global in the %s Loomarr theme", (global, theme) => {
    expect(renderStory({ theme: global }).theme).toBe(theme);
  });

  it("forwards the device's live safe-area insets to every workshop story", () => {
    expect(renderStory({ theme: "dark" }).insets).toEqual(device.insets);
  });
});

// The stories import native modules no test runner here resolves, so their CSF shape is read from
// the syntax tree.
const nativeStories = fileURLToPath(new URL("../../../native-stories", import.meta.url));
const storyFiles = readdirSync(nativeStories)
  .filter((name) => name.endsWith(".stories.tsx"))
  .sort();

type Program = ReturnType<typeof parse>["program"];
type Node = Program["body"][number] | NonNullable<Program["body"][number]> | { type: string };

const unwrap = (node: unknown): Record<string, unknown> | undefined => {
  const value = node as Record<string, unknown> | undefined;
  if (value?.type === "TSSatisfiesExpression" || value?.type === "TSAsExpression")
    return unwrap(value.expression);
  return value;
};

const property = (object: unknown, name: string) => {
  const value = unwrap(object);
  if (value?.type !== "ObjectExpression") return undefined;
  const found = (value.properties as { key?: { name?: string }; value?: unknown }[]).find(
    (entry) => entry.key?.name === name,
  );
  return unwrap(found?.value);
};

// The default export (the meta) and the named exports (the stories), as their declared values.
const readStories = (file: string) => {
  const source = readFileSync(`${nativeStories}/${file}`, "utf8");
  const { program } = parse(source, { sourceType: "module", plugins: ["typescript", "jsx"] });
  const bindings = new Map<string, unknown>();
  const exported: string[] = [];
  let meta: unknown;
  for (const statement of program.body as Node[]) {
    const node = statement as unknown as Record<string, never>;
    const declaration = (statement.type === "ExportNamedDeclaration" ? node.declaration : node) as
      | { declarations?: { id: { name: string }; init: unknown }[]; type: string }
      | undefined;
    for (const { id, init } of declaration?.declarations ?? []) {
      bindings.set(id.name, init);
      if (statement.type === "ExportNamedDeclaration") exported.push(id.name);
    }
    if (statement.type === "ExportNamedDeclaration") {
      for (const specifier of (node.specifiers ?? []) as { local: { name: string } }[])
        exported.push(specifier.local.name);
    }
    if (statement.type === "ExportDefaultDeclaration") {
      const target = node.declaration as unknown as { name?: string; type: string };
      meta = target.type === "Identifier" ? bindings.get(target.name ?? "") : target;
    }
  }
  return { meta, stories: exported.map((name) => bindings.get(name)) };
};

describe("native Storybook stories", () => {
  it("keeps a meaningful set of shared native modules in the workshop", () => {
    expect(storyFiles.length).toBeGreaterThanOrEqual(15);
  });

  it.each(storyFiles)("%s publishes an explicit light-mode state", (name) => {
    const lit = readStories(name).stories.filter(
      (story) => property(property(story, "globals"), "theme")?.value === "light",
    );
    expect(lit.length, `${name} needs a light story rendered through the native provider`).toBeGreaterThan(0);
  });

  it.each(storyFiles)("%s stays grouped by purpose", (name) => {
    expect(
      property(readStories(name).meta, "title")?.value,
      `${name} needs the same browsable grouping as the web workshop`,
    ).toMatch(/^Loomarr (?:Foundations|Components)\//);
  });
});
