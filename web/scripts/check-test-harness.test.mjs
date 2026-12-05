import assert from "node:assert/strict";
import { test } from "node:test";

import { compare, countQueryClients, countRoots, isTestFile, shrink } from "./check-test-harness.mjs";

test("counts createRoot calls, not mentions", () => {
  const source = `
    import { createRoot } from "react-dom/client";
    // createRoot(commented)
    const a: unknown = createRoot(document.body);
    const b = () => createRoot(<div />);
    const c = "createRoot(";
    const d = ReactDOM.createRoot(document.body);
  `;
  assert.equal(countRoots(source), 3);
});

test("counts a call through an import alias", () => {
  const source = `
    import { createRoot as mount } from "react-dom/client";
    import { createRoot as other } from "./elsewhere";
    mount(a);
    other(b);
  `;
  assert.equal(countRoots(source), 1);
});

test("counts new QueryClient, through an alias, not mentions or other classes", () => {
  const source = `
    import { QueryClient as Client } from "@tanstack/react-query";
    import { QueryClient as Foreign } from "./elsewhere";
    // new QueryClient(commented)
    const a = new Client();
    const b = () => new Client({ defaultOptions: {} });
    const c = new Foreign();
    const d = "new QueryClient(";
  `;
  assert.equal(countQueryClients(source), 2);
});

test("counts new QueryClient through a namespace import and from query-core", () => {
  const source = `
    import * as RQ from "@tanstack/react-query";
    import { QueryClient as CoreClient } from "@tanstack/query-core";
    import * as Other from "./elsewhere";
    const a = new RQ.QueryClient();
    const b = new CoreClient();
    const c = new Other.QueryClient();
  `;
  assert.equal(countQueryClients(source), 2);
});

test("a shared helper under src/test is a test file", () => {
  assert.equal(isTestFile("apps/web/src/test/requests-harness.tsx"), true);
  assert.equal(isTestFile("apps/web/src/routes/index.tsx"), false);
});

test("fails on a rise or a new file, passes on a fall", () => {
  assert.equal(compare({ "a.test.tsx": 1 }, { "a.test.tsx": 2 }).length, 1);
  assert.equal(compare({}, { "b.test.tsx": 1 }).length, 1);
  assert.deepEqual(compare({ "a.test.tsx": 2 }, { "a.test.tsx": 1 }), []);
});

test("writing only lowers counts and drops files", () => {
  assert.deepEqual(shrink({ a: 3, b: 1 }, { a: 1, c: 4 }), { a: 1 });
});
