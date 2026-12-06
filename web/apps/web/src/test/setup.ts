// Vitest global setup — jest-dom matchers (toBeInTheDocument, toHaveAccessibleName,
// …) for the Testing Library component tests. Loaded via vite.config test.setupFiles.
import { File as NodeFile } from "node:buffer";
import { configure } from "@testing-library/react";
import { afterAll, afterEach, beforeAll } from "vitest";
import { FakeEventSource } from "./fake-event-source";
import { installServerLifecycle } from "./msw/server";
import "@testing-library/jest-dom/vitest";

// Testing Library's async utilities (`findBy*`, `waitFor`) default to a 1000ms timeout, which is
// generous for one spec and tight for 156 running in parallel on a loaded machine.
//
// ⚠ This is a LOAD tolerance, not a correctness knob. It was raised in V50b because the Base UI
// migration turned a batch of `getBy` queries into `findBy` — popups now mount asynchronously —
// and the suite went from 2 intermittent failures to 6, every one of them passing in isolation.
// Waiting longer cannot make a broken assertion pass: a query that never resolves still fails,
// just later. What it removes is a red build caused by CPU contention rather than by the code.
configure({ asyncUtilTimeout: 5000 });

// jsdom has no EventSource; the SSE bus (core.useLoomarrEvents) constructs one on mount. The one
// shared fake lets components that open the stream render, and lets a test push spec frames down
// it with `FakeEventSource.broadcast`. Tests do not stub their own.
globalThis.EventSource = FakeEventSource as unknown as typeof EventSource;
afterEach(() => FakeEventSource.reset());

// DOM APIs jsdom doesn't implement, shimmed so components that use them can render in tests.
//
// ⚠ Only the DOM APIs the suite actually needs are shimmed; check by removing one and running it.
// Base UI needs no pointer-capture shims.
//
//   scrollIntoView
//       KEPT, but it was never the primitive's need: the caller is OUR OWN `search-command`
//       (`listRef.current?.querySelector(…)?.scrollIntoView`), which keeps the active ⌘K result in
//       view.
//
//   ResizeObserver
//       KEPT. The Guide's rows (react-virtual, in `ui/guide`) observe their scroller with one,
//       so its absence is one un-exercised render away from a confusing throw. `??=` makes
//       keeping it free.
Element.prototype.scrollIntoView ??= () => {};
globalThis.ResizeObserver ??= class {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
} as unknown as typeof ResizeObserver;

// The shared MSW server (V53d) — one mock layer for the whole suite, replacing the per-file
// `stubFetch` helpers that 31 test files each hand-rolled. See `./msw/server` for why the
// unhandled-request guard records-and-asserts instead of using `onUnhandledFrame: "error"`,
// which does not fail a test.
//
// ⚠ Installed globally but STARTS WITH NO HANDLERS. Every test declares the routes it needs via
// `server.use(...)`, and anything it did not declare fails BY NAME rather than getting an empty
// object — which is the whole point, and how this migration turned up ~40 defects that thirty-one
// green stubs had been hiding.
//
// ⚠ The migration is COMPLETE (V53e), and `scripts/check-retired.sh` now bans the old mechanism
// outright so a thirty-second stub cannot reappear. The single legitimate exception lives outside
// this app — `packages/api/src/mutator/mutator.test.ts` tests the fetch wrapper itself, below the
// layer MSW intercepts.
installServerLifecycle({ beforeAll, afterEach, afterAll });

// A FormData upload crosses from jsdom into Node's fetch (undici), and the two disagree about what
// a File is. vitest's jsdom environment installs jsdom's FormData, File and Blob as globals but
// keeps Node's fetch. MSW's fetch interceptor rebuilds each request with vitest's compat Request,
// which copies a jsdom file part into a Node Blob and drops its name. Undici then wraps that Blob
// with `new File([blob], "blob")`, and it resolves `File` on the global object when that line
// runs, so in a test it constructs jsdom's File. On Node 22 the part is sent as "blob". On Node 26
// the part also loses its bytes: jsdom stringifies the Node Blob it is handed into a File holding
// the text "[object Blob]", and undici reads a foreign File only through `stream()`, which jsdom's
// File lacks. Undici writes none of the part's bytes while Content-Length counts them, and fetch
// rejects with "fetch failed" (RequestContentLengthMismatchError).
//
// The wrapper rebuilds a FormData body as Node's own FormData of node:buffer Files, keeping each
// file's bytes, name, type and lastModified. Undici accepts those as they are and never
// constructs a File. It covers `fetch(url, { body: formData })`, the shape the orval mutator
// sends; a FormData inside a prebuilt `Request` passes through unconverted. It wraps the fetch MSW
// installs, so it is installed after `listen`.
// Undici's multipart parser constructs `File` the same way, so a handler that calls
// `request.formData()` on a file upload fails undici's own type check. Such a handler reads the
// raw body instead (`upload-body.test.ts`).
//
// Node exposes its FormData only on the global jsdom replaced; a form undici parses is one.
const NodeFormData = (await new Response(new URLSearchParams()).formData()).constructor as typeof FormData;
const toNodeFormData = async (form: FormData): Promise<FormData> => {
  const nodeForm = new NodeFormData();
  for (const [name, value] of form) {
    if (typeof value === "string") {
      nodeForm.append(name, value);
      continue;
    }
    const bytes = await value.arrayBuffer();
    const options = { type: value.type, lastModified: value.lastModified };
    nodeForm.append(name, new NodeFile([bytes], value.name, options) as unknown as File);
  }
  return nodeForm;
};
let interceptedFetch: typeof fetch | undefined;
beforeAll(() => {
  const mswFetch = globalThis.fetch;
  interceptedFetch = mswFetch;
  globalThis.fetch = async (input, init) =>
    init?.body instanceof FormData
      ? mswFetch(input, { ...init, body: await toNodeFormData(init.body) })
      : mswFetch(input, init);
});
afterAll(() => {
  if (interceptedFetch) globalThis.fetch = interceptedFetch;
});
