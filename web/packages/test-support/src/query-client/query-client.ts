import { QueryClient, type QueryClientConfig } from "@tanstack/react-query";

/**
 * A QueryClient for tests: queries and mutations never retry, so a failing request settles on its
 * first answer instead of waiting out a backoff. `options` merge over those defaults, and a
 * caller's `defaultOptions.queries` or `defaultOptions.mutations` keep the retry default for the
 * keys they leave out.
 */
const createTestQueryClient = (options: QueryClientConfig = {}): QueryClient =>
  new QueryClient({
    ...options,
    defaultOptions: {
      ...options.defaultOptions,
      queries: { retry: false, ...options.defaultOptions?.queries },
      mutations: { retry: false, ...options.defaultOptions?.mutations },
    },
  });

export { createTestQueryClient };
