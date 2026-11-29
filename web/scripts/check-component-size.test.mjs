import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { isSourceFile, LIMIT, shrink, violations } from "./check-component-size.mjs";

describe("component-size ratchet", () => {
  it("measures source files and leaves out tests, stories and generated files", () => {
    assert.equal(isSourceFile("channel-filler.tsx"), true);
    assert.equal(isSourceFile("channel-filler.type.ts"), true);
    assert.equal(isSourceFile("channel-filler.test.tsx"), false);
    assert.equal(isSourceFile("channel-filler.stories.tsx"), false);
    assert.equal(isSourceFile("routeTree.gen.ts"), false);
    assert.equal(isSourceFile("index.css"), false);
  });

  it("fails an unlisted file over the limit and a listed file that grew", () => {
    assert.equal(violations({ a: LIMIT }, {}).length, 0);
    assert.equal(violations({ a: LIMIT + 1 }, {}).length, 1);
    assert.equal(violations({ a: 500 }, { a: 499 }).length, 1);
    assert.equal(violations({ a: 450 }, { a: 450 }).length, 0);
  });

  it("fails an entry left above its file's size, so the ledger cannot hold slack", () => {
    assert.match(violations({ a: 450 }, { a: 499 })[0], /component-size:update/);
    assert.equal(violations({ a: 30 }, { a: 499 }).length, 1);
    assert.equal(violations({}, { gone: 499 }).length, 1);
  });

  it("only lowers or drops ledger entries, never adds", () => {
    assert.deepEqual(shrink({ a: 480, b: 400, c: 900, d: 520 }, { a: 490, b: 490, d: 500 }), {
      a: 480,
      d: 500,
    });
  });
});
