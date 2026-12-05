// Proves the boundary lint's `loomarr-components-never-import-app-domains` rule: a fixture app
// whose component reaches into a domain is cruised with the real rule, beside a domain that
// imports a component (the allowed direction).
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { cruise } from "dependency-cruiser";

const config = createRequire(import.meta.url)("../.dependency-cruiser.cjs");

test("a Loomarr component may not import suggest or channels, while a domain may import a component", async () => {
  const root = mkdtempSync(join(tmpdir(), "loomarr-components-rule-"));
  try {
    const files = {
      "apps/web/src/suggest/helper.js": "export const helper = 1;\n",
      "apps/web/src/channels/hook.js": "export const hook = 1;\n",
      "apps/web/src/components/loomarr/a/leaks-suggest.js": 'import "../../../suggest/helper.js";\n',
      "apps/web/src/components/loomarr/b/leaks-channels.js": 'import "../../../channels/hook.js";\n',
      "apps/web/src/components/loomarr/c/clean.js": "export const clean = 1;\n",
      "apps/web/src/suggest/uses-component.js": 'import "../components/loomarr/c/clean.js";\n',
    };
    for (const [path, source] of Object.entries(files)) {
      mkdirSync(join(root, dirname(path)), { recursive: true });
      writeFileSync(join(root, path), source);
    }
    const forbidden = config.forbidden.filter(
      (rule) => rule.name === "loomarr-components-never-import-app-domains",
    );
    assert.equal(forbidden.length, 1);
    const { output } = await cruise(["apps"], { baseDir: root, validate: true, ruleSet: { forbidden } });
    assert.deepEqual(output.summary.violations.map((violation) => violation.from).sort(), [
      "apps/web/src/components/loomarr/a/leaks-suggest.js",
      "apps/web/src/components/loomarr/b/leaks-channels.js",
    ]);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
