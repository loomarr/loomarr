import { LoomarrProvider, type LoomarrTheme } from "@loomarr/design-system";
import { type QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { type RenderOptions, type RenderResult, render } from "@testing-library/react";
import { Fragment, type PropsWithChildren, type ReactNode } from "react";

import { createTestQueryClient } from "../query-client";

type RenderUiOptions = RenderOptions & {
  theme?: LoomarrTheme;
  /** The client the tree reads; a fresh `createTestQueryClient()` when omitted. */
  queryClient?: QueryClient;
};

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
  {
    theme = "dark",
    queryClient = createTestQueryClient(),
    wrapper: Wrapper = Fragment,
    ...options
  }: RenderUiOptions = {},
): RenderUiResult => ({
  ...render(node, {
    ...options,
    wrapper: ({ children }: PropsWithChildren) => (
      <LoomarrProvider theme={theme}>
        <QueryClientProvider client={queryClient}>
          <Wrapper>{children}</Wrapper>
        </QueryClientProvider>
      </LoomarrProvider>
    ),
  }),
  queryClient,
});

export { cleanup } from "@testing-library/react";
export type { RenderUiOptions, RenderUiResult };
export { renderUi };
