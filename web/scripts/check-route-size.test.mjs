import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { isRouteFile, LIMIT, lineCount, shrink, violations } from "./check-route-size.mjs";

describe("route-size ratchet", () => {
  it("measures the `-` page bodies TanStack Router leaves out of the route tree", () => {
    assert.equal(isRouteFile("-channel-programming.tsx"), true);
    assert.equal(isRouteFile("info.tsx"), true);
    assert.equal(isRouteFile("-channel-programming.test.tsx"), false);
    assert.equal(isRouteFile("info.stories.tsx"), false);
  });

  it("counts lines without the trailing newline", () => {
    assert.equal(lineCount("a\nb\n"), 2);
  });

  it("fails an unlisted file over the limit and a listed file that grew", () => {
    assert.equal(violations({ a: LIMIT }, {}).length, 0);
    assert.equal(violations({ a: LIMIT + 1 }, {}).length, 1);
    assert.equal(violations({ a: 100 }, { a: 99 }).length, 1);
    assert.equal(violations({ a: 90 }, { a: 90 }).length, 0);
  });

  it("fails an entry left above its file's size, so the ledger cannot hold slack", () => {
    assert.match(violations({ a: 90 }, { a: 99 })[0], /route-size:update/);
    assert.equal(violations({ a: 30 }, { a: 99 }).length, 1);
    assert.equal(violations({}, { gone: 99 }).length, 1);
  });

  it("only lowers or drops ledger entries, never adds", () => {
    assert.deepEqual(shrink({ a: 80, b: 40, c: 200, d: 120 }, { a: 90, b: 90, d: 100 }), { a: 80, d: 100 });
  });
});
