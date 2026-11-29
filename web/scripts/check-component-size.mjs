// The component-size ratchet (#4706), the sibling of check-route-size.mjs. A web source file over
// LIMIT lines must be in apps/web/component-size.json at exactly the lines it has: a file that grew
// fails, and so does an entry left above its file's size, which `--write` lowers or drops. `--write`
// never raises or adds one.
// With no ledger, `--write` records the current state.
import { existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { lineCount } from "./check-route-size.mjs";

const LIMIT = 400;
const appRoot = fileURLToPath(new URL("../apps/web/", import.meta.url));
const ledgerPath = join(appRoot, "component-size.json");
const NOTE =
  "Web source files over 400 lines, maintained by web/scripts/check-component-size.mjs. Counts may only fall: `pnpm component-size:update` shrinks them. Never raise one to pass the check.";

// Generated `.gen.ts` files are left out: routeTree.gen.ts is gitignored and its size follows the
// route list, not anything a person can split.
const isSourceFile = (name) => /\.tsx?$/.test(name) && !/\.(?:test|stories|gen)\./.test(name);

const sourceFiles = (directory) =>
  readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const path = join(directory, entry.name);
    if (entry.isDirectory()) return sourceFiles(path);
    return isSourceFile(entry.name) ? [path] : [];
  });

const oversized = (sizes) => Object.fromEntries(Object.entries(sizes).filter(([, n]) => n > LIMIT));

const violations = (sizes, ledger) => [
  ...Object.entries(oversized(sizes))
    .filter(([file, n]) => n > (ledger[file] ?? 0))
    .map(
      ([file, n]) =>
        `${file}: ${n} lines (allowed ${ledger[file] ?? LIMIT}). Split it into subcomponents or hooks.`,
    ),
  ...Object.entries(ledger)
    .filter(([file, allowed]) => allowed > (sizes[file] ?? 0))
    .map(
      ([file, allowed]) =>
        `${file}: the ledger allows ${allowed} but the file has ${sizes[file] ?? 0}. Run \`pnpm component-size:update\`.`,
    ),
];

const shrink = (sizes, ledger) =>
  Object.fromEntries(
    Object.entries(ledger)
      .filter(([file]) => (sizes[file] ?? 0) > LIMIT)
      .map(([file, allowed]) => [file, Math.min(allowed, sizes[file])]),
  );

const main = () => {
  const sizes = Object.fromEntries(
    sourceFiles(join(appRoot, "src"))
      .map((path) => [relative(appRoot, path).split(sep).join("/"), lineCount(readFileSync(path, "utf8"))])
      .sort(([a], [b]) => a.localeCompare(b)),
  );
  const ledger = existsSync(ledgerPath) ? JSON.parse(readFileSync(ledgerPath, "utf8")).files : undefined;

  if (process.argv.includes("--write")) {
    const files = ledger ? shrink(sizes, ledger) : oversized(sizes);
    writeFileSync(ledgerPath, `${JSON.stringify({ note: NOTE, files }, null, 2)}\n`);
    return;
  }
  const found = violations(sizes, ledger ?? {});
  if (found.length > 0) {
    console.error(`Source files disagree with component-size.json:\n  ${found.join("\n  ")}`);
    process.exit(1);
  }
  console.log("component-size: within the ledger");
};

if (process.argv[1] === fileURLToPath(import.meta.url)) main();

export { isSourceFile, LIMIT, shrink, violations };
