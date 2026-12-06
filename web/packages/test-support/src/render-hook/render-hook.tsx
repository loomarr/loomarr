import type { QueryClient } from "@tanstack/react-query";
import { type RenderHookOptions, type RenderHookResult, renderHook } from "@testing-library/react";

import { type ProviderOptions, providerStack } from "../providers";

type RenderHookUiOptions<Props> = Omit<RenderHookOptions<Props>, "wrapper"> & ProviderOptions;

type RenderHookUiResult<Result, Props> = RenderHookResult<Result, Props> & {
  /** The client the hook was mounted with, for seeding or inspecting the cache. */
  queryClient: QueryClient;
};

/**
 * Mounts a hook under the same providers as `renderUi`: LoomarrProvider, then a
 * QueryClientProvider (the caller's `queryClient` or a fresh one, returned on the result), then
 * the caller's `wrapper` innermost. All three are wrappers, so `rerender` keeps them.
 */
const renderHookUi = <Result, Props = undefined>(
  hook: (props: Props) => Result,
  { theme, queryClient, wrapper, ...options }: RenderHookUiOptions<Props> = {},
): RenderHookUiResult<Result, Props> => {
  const stack = providerStack({ theme, queryClient, wrapper });
  return {
    ...renderHook(hook, { ...options, wrapper: stack.wrapper }),
    queryClient: stack.queryClient,
  };
};

export type { RenderHookUiOptions, RenderHookUiResult };
export { renderHookUi };
