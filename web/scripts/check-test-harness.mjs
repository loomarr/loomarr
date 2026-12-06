// The test-harness ledger (#4706). A universal package's component test mounts with `renderUi` from
// @loomarr/test-support (or Testing Library's `render`), not with a React root it creates itself.
// This counts the `createRoot(...)` calls in each test file, and, in a second section, its
// `new QueryClient(...)` calls: a test builds its client with `createTestQueryClient` or takes the
// one `renderUi` returns. A third section counts `<QueryClientProvider>` elements: a test mounts
// through `renderUi` or `renderHookUi`, which supply the provider.
//
// The committed ledger (test-harness.json) is a ratchet, like primitive-bypass.json: the check fails
// when a file's count rises or a file is new to it, and `--write` only lowers counts and drops
// files. With no ledger yet, `--write` records the current state.
import { existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { parse } from "@babel/parser";

const webRoot = fileURLToPath(new URL("../", import.meta.url));
const ledgerPath = join(webRoot, "test-harness.json");

const LEDGER_NOTE =
  "createRoot calls (files), `new QueryClient` calls (queryClients) and <QueryClientProvider> elements (queryClientProviders) left in tests, maintained by web/scripts/check-test-harness.mjs. Counts may only fall: mount with renderUi or renderHookUi from @loomarr/test-support and run `pnpm test-harness:update`. Never raise one to pass the check. The packages/design-system files keep their own roots because a dependency on test-support is a package cycle; the packages/ui/tests/library-* files belong to the library redesign (#4641). packages/core/tests/events.test.ts keeps its QueryClients because core is a layer-1 package that the dependency-cruiser boundary forbids from depending on test-support.";

// A test file, a file under a tests/ folder, or a shared helper under src/test/ (where wrappers that
// many tests mount live).
const isTestFile = (path) =>
  /\.test\.tsx?$/.test(path) || /\/tests\/.*\.tsx?$/.test(path) || /\/src\/test\/.*\.tsx?$/.test(path);

const testFiles = (directory) =>
  readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    if (["node_modules", "dist", "generated"].includes(entry.name)) return [];
    const path = join(directory, entry.name);
    if (entry.isDirectory()) return testFiles(path);
    return isTestFile(path.split(sep).join("/")) ? [path] : [];
  });

// A `.ts` file reads `<T>value` as a type assertion, which the jsx plugin would refuse.
const parseSource = (source, jsx) =>
  parse(source, { sourceType: "module", plugins: jsx ? ["typescript", "jsx"] : ["typescript"] });

const countMatching = (ast, matches) => {
  let count = 0;
  const visit = (node) => {
    if (Array.isArray(node)) return node.forEach(visit);
    if (!node || typeof node.type !== "string") return;
    if (matches(node)) count += 1;
    Object.values(node).forEach(visit);
  };
  visit(ast.program);
  return count;
};

const importedNames = (ast, module, name) => {
  const names = new Set([name]);
  for (const statement of ast.program.body) {
    if (statement.type !== "ImportDeclaration" || statement.source.value !== module) continue;
    for (const specifier of statement.specifiers) {
      if (specifier.imported?.name === name) names.add(specifier.local.name);
    }
  }
  return names;
};

const countRoots = (source, { jsx = true } = {}) => {
  const ast = parseSource(source, jsx);
  // `createRoot(...)`, `ReactDOM.createRoot(...)`, and whatever name an import gives it.
  const names = importedNames(ast, "react-dom/client", "createRoot");
  return countMatching(
    ast,
    (node) => node.type === "CallExpression" && names.has((node.callee.property ?? node.callee).name),
  );
};

const queryModules = ["@tanstack/react-query", "@tanstack/query-core"];

const namespaceNames = (ast, modules) =>
  new Set(
    ast.program.body
      .filter(
        (statement) => statement.type === "ImportDeclaration" && modules.includes(statement.source.value),
      )
      .flatMap((statement) => statement.specifiers)
      .filter((specifier) => specifier.type === "ImportNamespaceSpecifier")
      .map((specifier) => specifier.local.name),
  );

// `new QueryClient(...)`, under whatever name an import from react-query or query-core gives it,
// and `new RQ.QueryClient(...)` through a namespace import. A test builds its client with
// `createTestQueryClient` or takes the one `renderUi` returns.
const countQueryClients = (source, { jsx = true } = {}) => {
  const ast = parseSource(source, jsx);
  const names = new Set(queryModules.flatMap((module) => [...importedNames(ast, module, "QueryClient")]));
  const namespaces = namespaceNames(ast, queryModules);
  return countMatching(ast, (node) => {
    if (node.type !== "NewExpression") return false;
    const { callee } = node;
    if (callee.type === "MemberExpression") {
      return namespaces.has(callee.object.name) && callee.property.name === "QueryClient";
    }
    return names.has(callee.name);
  });
};

// `<QueryClientProvider>` elements, under whatever name an import gives the component, and
// `<RQ.QueryClientProvider>` through a namespace import. A test mounts through `renderUi` or
// `renderHookUi`, which supply the provider.
const countQueryClientProviders = (source, { jsx = true } = {}) => {
  const ast = parseSource(source, jsx);
  const names = importedNames(ast, "@tanstack/react-query", "QueryClientProvider");
  const namespaces = namespaceNames(ast, ["@tanstack/react-query"]);
  return countMatching(ast, (node) => {
    if (node.type !== "JSXOpeningElement") return false;
    const { name } = node;
    if (name.type === "JSXMemberExpression") {
      return namespaces.has(name.object.name) && name.property.name === "QueryClientProvider";
    }
    return names.has(name.name);
  });
};

const compare = (ledger, current, what = "createRoot") =>
  Object.entries(current)
    .filter(([file, count]) => count > (ledger[file] ?? 0))
    .map(([file, count]) => `${file}: ${count} ${what} call(s), ledger allows ${ledger[file] ?? 0}`);

const shrink = (ledger, current) =>
  Object.fromEntries(
    Object.entries(ledger)
      .filter(([file]) => current[file])
      .map(([file, count]) => [file, Math.min(count, current[file])]),
  );

const scanWith = (count, { skip = () => false } = {}) =>
  Object.fromEntries(
    ["apps", "packages"]
      .flatMap((root) => testFiles(join(webRoot, root)))
      .map((path) => [relative(webRoot, path).split(sep).join("/"), path])
      .filter(([file]) => !skip(file))
      .map(([file, path]) => [file, count(readFileSync(path, "utf8"), { jsx: path.endsWith(".tsx") })])
      .filter(([, n]) => n > 0)
      .sort(([a], [b]) => a.localeCompare(b)),
  );

const scan = () => ({
  files: scanWith(countRoots),
  // test-support owns `createTestQueryClient`, the one place a test client is built.
  queryClients: scanWith(countQueryClients, { skip: (file) => file.startsWith("packages/test-support/") }),
  // test-support's own tests exercise the provider the helpers mount.
  queryClientProviders: scanWith(countQueryClientProviders, {
    skip: (file) => file.startsWith("packages/test-support/"),
  }),
});

const save = (ledger) =>
  writeFileSync(ledgerPath, `${JSON.stringify({ note: LEDGER_NOTE, ...ledger }, null, 2)}\n`);

const main = () => {
  const current = scan();
  const write = process.argv.includes("--write");
  if (!existsSync(ledgerPath)) {
    if (!write) throw new Error("test-harness.json is missing; run `pnpm test-harness:update`");
    save(current);
    return;
  }
  const ledger = JSON.parse(readFileSync(ledgerPath, "utf8"));
  // A section the ledger lacks is recorded by `--write`, like a missing ledger.
  const missing = Object.keys(current).filter((section) => !ledger[section]);
  if (missing.length > 0 && !write) {
    throw new Error(`test-harness.json lacks ${missing.join(", ")}; run \`pnpm test-harness:update\``);
  }
  const failures = [
    ...(ledger.files ? compare(ledger.files, current.files) : []),
    ...(ledger.queryClients ? compare(ledger.queryClients, current.queryClients, "new QueryClient") : []),
    ...(ledger.queryClientProviders
      ? compare(ledger.queryClientProviders, current.queryClientProviders, "<QueryClientProvider>")
      : []),
  ];
  if (failures.length > 0) {
    console.error(
      `${failures.join("\n")}\nMount with renderUi from @loomarr/test-support, and build a client with createTestQueryClient (or take the one renderUi returns).`,
    );
    process.exitCode = 1;
    return;
  }
  if (write) {
    save({
      files: ledger.files ? shrink(ledger.files, current.files) : current.files,
      queryClients: ledger.queryClients
        ? shrink(ledger.queryClients, current.queryClients)
        : current.queryClients,
      queryClientProviders: ledger.queryClientProviders
        ? shrink(ledger.queryClientProviders, current.queryClientProviders)
        : current.queryClientProviders,
    });
  }
};

if (process.argv[1] === fileURLToPath(import.meta.url)) main();

export { compare, countQueryClientProviders, countQueryClients, countRoots, isTestFile, shrink };
