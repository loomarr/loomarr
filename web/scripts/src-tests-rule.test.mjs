// Proves the boundary lint's `no-tests-in-src` rule: a fixture workspace with one test in src/ and
// one in tests/ is cruised with the real rule.
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { cruise } from "dependency-cruiser";

const config = createRequire(import.meta.url)("../.dependency-cruiser.cjs");

test("the boundary lint rejects a test in a package's src/ and accepts one in tests/", async () => {
  const root = mkdtempSync(join(tmpdir(), "src-tests-rule-"));
  try {
    const files = {
      "packages/core/src/a/a.js": "export const a = 1;\n",
      "packages/core/src/a/a.test.js": 'import "./a.js";\n',
      "packages/core/a.js": 'export * from "./src/a/a.js";\n',
      "packages/core/tests/a.test.js": 'import "../a.js";\n',
    };
    for (const [path, source] of Object.entries(files)) {
      mkdirSync(join(root, dirname(path)), { recursive: true });
      writeFileSync(join(root, path), source);
    }
    const forbidden = config.forbidden.filter((rule) => rule.name === "no-tests-in-src");
    const { output } = await cruise(["packages"], { baseDir: root, validate: true, ruleSet: { forbidden } });
    assert.deepEqual(
      output.summary.violations.map((violation) => violation.from),
      ["packages/core/src/a/a.test.js"],
    );
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
