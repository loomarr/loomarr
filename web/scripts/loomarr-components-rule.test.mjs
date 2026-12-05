// Proves the boundary lint's `loomarr-components-never-import-app-domains` rule: a fixture app
// whose components reach into a domain, by relative path and through the `@/` alias, is cruised
// with the real rule and the real alias resolution, beside a domain that imports a component (the
// allowed direction).
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { cruise } from "dependency-cruiser";

const config = createRequire(import.meta.url)("../.dependency-cruiser.cjs");
const RULE = "loomarr-components-never-import-app-domains";

test("a Loomarr component may not import suggest or channels, while a domain may import a component", async () => {
  const root = mkdtempSync(join(tmpdir(), "loomarr-components-rule-"));
  try {
    const files = {
      // The workspace's own resolution config, which maps `@/` to apps/web/src.
      "tsconfig.base.json": readFileSync(new URL("../tsconfig.base.json", import.meta.url), "utf8"),
      "tsconfig.depcruise.json": readFileSync(new URL("../tsconfig.depcruise.json", import.meta.url), "utf8"),
      "apps/web/src/suggest/helper.ts": "export const helper = 1;\n",
      "apps/web/src/channels/hook.ts": "export const hook = 1;\n",
      "apps/web/src/components/loomarr/a/leaks-suggest.ts": 'import "../../../suggest/helper";\n',
      "apps/web/src/components/loomarr/b/leaks-channels.ts": 'import "../../../channels/hook";\n',
      "apps/web/src/components/loomarr/c/clean.ts": "export const clean = 1;\n",
      "apps/web/src/components/loomarr/d/leaks-by-alias.ts": 'import "@/suggest/helper";\n',
      "apps/web/src/suggest/uses-component.ts": 'import "@/components/loomarr/c/clean";\n',
    };
    for (const [path, source] of Object.entries(files)) {
      mkdirSync(join(root, dirname(path)), { recursive: true });
      writeFileSync(join(root, path), source);
    }
    const forbidden = config.forbidden.filter((rule) => rule.name === RULE);
    assert.equal(forbidden.length, 1);
    assert.equal(forbidden[0].severity, "error");
    // The real parser, resolver and tsconfig options, run from the workspace root as the lint runs,
    // so `@/` resolves the way it does there (the alias plugin reads the tsconfig relative to cwd).
    const cwd = process.cwd();
    process.chdir(root);
    let output;
    try {
      ({ output } = await cruise(["apps"], {
        validate: true,
        ruleSet: { forbidden, options: config.options },
      }));
    } finally {
      process.chdir(cwd);
    }
    const violations = output.summary.violations;
    assert.deepEqual(violations.map((violation) => violation.from).sort(), [
      "apps/web/src/components/loomarr/a/leaks-suggest.ts",
      "apps/web/src/components/loomarr/b/leaks-channels.ts",
      "apps/web/src/components/loomarr/d/leaks-by-alias.ts",
    ]);
    for (const violation of violations) assert.equal(violation.rule.name, RULE);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
