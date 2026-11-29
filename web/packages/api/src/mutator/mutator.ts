// The shared fetch mutator orval's generated hooks call (frontend-design §4.2 —
// packages/api is platform-agnostic; TanStack Query runs on RN too). It encodes
// Loomarr's transport contract once:
//   - same-origin, relative URLs (the SPA is embedded; Vite proxies /v1 in dev)
//   - cookie session auth (credentials: include) — §11
//   - the double-submit CSRF header on state-changing requests (§11)
//   - RFC 7807 problem+json surfaced as a typed error (rendered by ErrorState, §3)

import type { z } from "zod";
import type { ErrorModel } from "../../generated/model";

class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly problem: ErrorModel,
    readonly requestId?: string,
  ) {
    super(problem.title || problem.detail || `HTTP ${status}`);
    this.name = "ApiError";
  }
}

// An answer whose body is not JSON: a proxy's failure page, or an app page answering an API path.
// A client that is checking an address reads this as "not a Loomarr server".
class UnreadableResponseError extends ApiError {
  constructor(status: number, requestId?: string) {
    super(
      status,
      { status, title: "Loomarr's server didn't answer properly", detail: `HTTP ${status}` },
      requestId,
    );
  }
}

// Normalize any thrown value into an RFC 7807 problem. Lives here beside ApiError, not
// in the component that renders it: an unknown → ErrorModel coercion has no DOM surface,
// and mobile needs the identical mapping the day it renders its first failed request.
const toProblem = (err: unknown): ErrorModel => {
  if (err instanceof ApiError) return err.problem;
  if (err instanceof Error) return { title: err.message };
  return { title: "Something went wrong" };
};

// importSchemas loads a module of response schemas that a client keeps out of its first download. A
// page that outlives a redeploy asks for a chunk the server has replaced, which fails as a typed
// ApiError (status 0, no answer was read) rather than the bundler's plain Error.
const importSchemas = async <T>(load: () => Promise<T>): Promise<T> => {
  try {
    return await load();
  } catch (cause) {
    const error = new ApiError(0, { title: "Couldn't load part of Loomarr. Reload and try again." });
    error.cause = cause;
    throw error;
  }
};

// readResponse is how every Loomarr client reads an answer: an empty body is undefined, a JSON
// body is parsed, and a refusal is a typed ApiError carrying its problem+json. The status decides
// before the body is parsed, because a proxy in front of the server answers a failure with an
// HTML page; a body that is not JSON (a failure page, or an app page answering an API path) is
// an UnreadableResponseError, never the parser's SyntaxError.
const readResponse = async (res: Response): Promise<unknown> => {
  const requestId = res.headers.get("X-Request-Id") ?? undefined;
  const text = await res.text();
  let body: unknown;
  try {
    body = text ? JSON.parse(text) : undefined;
  } catch {
    throw new UnreadableResponseError(res.status, requestId);
  }
  if (!res.ok)
    throw new ApiError(res.status, (body as ErrorModel | undefined) ?? { status: res.status }, requestId);
  return body;
};

// A successful answer that is not the shape the caller reads: another service on the address, or a
// server and client that disagree about a field.
class ContractError extends Error {
  constructor(
    readonly url: string,
    readonly status: number,
    readonly issues: z.core.$ZodIssue[],
  ) {
    super("Loomarr's server didn't answer properly");
    this.name = "ContractError";
  }
}

// readBody is readResponse for a client that holds its own request function (a device's base URL
// and token) and so cannot use the generated hooks. The schema names only the fields the caller
// reads: anything else in the body is dropped, so a newer server's additions do not fail the parse.
// A refusal is an ApiError. `failure` is the caller's own sentence for the screen: it replaces the
// error's title, and the status follows it.
const readBody = async <S extends z.ZodType>(
  response: Response,
  schema: S,
  failure?: string,
): Promise<z.output<S>> => {
  const answer = await readResponse(response).catch((error: unknown) => {
    if (failure === undefined || response.ok || !(error instanceof ApiError)) throw error;
    throw new ApiError(
      error.status,
      { ...error.problem, title: `${failure} (${error.status}).` },
      error.requestId,
    );
  });
  const parsed = schema.safeParse(answer);
  if (!parsed.success) throw new ContractError(response.url, response.status, parsed.error.issues);
  return parsed.data;
};

const CSRF_HEADER = "X-Loomarr-Csrf";
type ApiFailure = { requestId: string; status: number };
let apiFailureObserver: ((failure: ApiFailure) => void) | undefined;
const observeApiFailures = (observer: (failure: ApiFailure) => void) => {
  apiFailureObserver = observer;
  return () => {
    if (apiFailureObserver === observer) apiFailureObserver = undefined;
  };
};
type InitialAuthGlobal = typeof globalThis & {
  __loomarrInitialAuthResponse?: Promise<Response>;
};

const customFetch = async <T>(url: string, options: RequestInit = {}): Promise<T> => {
  const method = (options.method ?? "GET").toUpperCase();
  const headers = new Headers(options.headers);
  if (method !== "GET" && method !== "HEAD") headers.set(CSRF_HEADER, "1");

  // The embedded document starts its one inevitable auth read while the entry graph is
  // downloading. Adopt that Response here so the route guard keeps its single-query and
  // error semantics without serializing auth behind JavaScript evaluation. React Native
  // never defines this optional browser bootstrap, so the shared transport remains portable.
  const initialAuthGlobal = globalThis as InitialAuthGlobal;
  const prefetchedAuth =
    method === "GET" && url === "/v1/auth/me" ? initialAuthGlobal.__loomarrInitialAuthResponse : undefined;
  if (prefetchedAuth) delete initialAuthGlobal.__loomarrInitialAuthResponse;
  const res = await (prefetchedAuth ?? fetch(url, { ...options, headers, credentials: "include" }));

  if (!res.ok) {
    const requestId = res.headers.get("X-Request-Id") ?? undefined;
    if (requestId && url !== "/v1/diagnostics/client-events")
      apiFailureObserver?.({ requestId, status: res.status });
  }
  const body = await readResponse(res);
  // orval's fetch client expects the response ENVELOPE (like axios's response), not the
  // bare body — the generated hooks type `data` as `{ status, data }`, so a caller reads
  // `useX().data?.data`. Returning the raw body here typechecks (via the cast) but is
  // undefined at runtime; return the envelope.
  return { status: res.status, data: body, headers: res.headers } as T;
};

export type { ApiFailure };
export {
  ApiError,
  ContractError,
  customFetch,
  importSchemas,
  observeApiFailures,
  readBody,
  readResponse,
  toProblem,
  UnreadableResponseError,
};
