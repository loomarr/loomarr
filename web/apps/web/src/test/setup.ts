// Vitest global setup — jest-dom matchers (toBeInTheDocument, toHaveAccessibleName,
// …) for the Testing Library component tests. Loaded via vite.config test.setupFiles.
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
//
//   Blob.prototype.stream
//       KEPT. jsdom's Blob and File have no `stream()`, and the request goes out through Node's
//       fetch (undici) with jsdom's FormData as its body. Undici reads a FormData file part that
//       is not one of its own Blobs only through `stream()`: without it the file's bytes are
//       dropped while Content-Length still counts them, and undici rejects the upload with
//       "fetch failed" (RequestContentLengthMismatchError) once the body finishes writing. A
//       handler that answers before then hides the short body; one that waits does not.
Element.prototype.scrollIntoView ??= () => {};
globalThis.ResizeObserver ??= class {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
} as unknown as typeof ResizeObserver;
const blobStream = {
  stream(this: Blob) {
    const blob = this;
    return new ReadableStream({
      async start(controller) {
        controller.enqueue(new Uint8Array(await blob.arrayBuffer()));
        controller.close();
      },
    });
  },
};
Blob.prototype.stream ??= blobStream.stream;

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
