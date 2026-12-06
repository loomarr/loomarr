import type { QueryClient } from "@tanstack/react-query";
import { type RenderOptions, type RenderResult, render } from "@testing-library/react";
import type { ReactNode } from "react";

import { type ProviderOptions, providerStack } from "../providers";

type RenderUiOptions = Omit<RenderOptions, "wrapper"> & ProviderOptions;

type RenderUiResult = RenderResult & {
  /** The client the tree was mounted with, for seeding or inspecting the cache. */
  queryClient: QueryClient;
};

/**
 * Mounts a node inside LoomarrProvider (dark unless asked) and a QueryClientProvider, taking
 * Testing Library's render options. The client is the caller's `queryClient` or a fresh one, and
 * comes back on the result. A caller's `wrapper` goes inside both providers, so it may mount its
 * own QueryClientProvider to override the client. All three are wrappers, so `rerender` keeps them.
 * Where vitest globals are off, Testing Library does not unmount by itself, so those suites call
 * `cleanup` in `afterEach`.
 */
const renderUi = (
  node: ReactNode,
  { theme, queryClient, wrapper, ...options }: RenderUiOptions = {},
): RenderUiResult => {
  const stack = providerStack({ theme, queryClient, wrapper });
  return {
    ...render(node, { ...options, wrapper: stack.wrapper }),
    queryClient: stack.queryClient,
  };
};

export { cleanup } from "@testing-library/react";
export type { RenderUiOptions, RenderUiResult };
export { renderUi };
