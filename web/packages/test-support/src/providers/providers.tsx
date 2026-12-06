import { LoomarrProvider, type LoomarrTheme } from "@loomarr/design-system";
import { type QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Fragment, type JSXElementConstructor, type PropsWithChildren, type ReactNode } from "react";

import { createTestQueryClient } from "../query-client";

type ProviderOptions = {
  theme?: LoomarrTheme;
  /** The client the tree reads; a fresh `createTestQueryClient()` when omitted. */
  queryClient?: QueryClient;
  /** Mounted inside both providers. */
  wrapper?: JSXElementConstructor<{ children: ReactNode }>;
};

/**
 * The provider stack every test mount shares: LoomarrProvider (dark unless asked), then a
 * QueryClientProvider, then the caller's wrapper innermost. It returns the client with the
 * `wrapper` component to hand Testing Library, so `rerender` keeps all three.
 */
const providerStack = ({
  theme = "dark",
  queryClient = createTestQueryClient(),
  wrapper: Wrapper = Fragment,
}: ProviderOptions) => ({
  queryClient,
  wrapper: ({ children }: PropsWithChildren) => (
    <LoomarrProvider theme={theme}>
      <QueryClientProvider client={queryClient}>
        <Wrapper>{children}</Wrapper>
      </QueryClientProvider>
    </LoomarrProvider>
  ),
});

export type { ProviderOptions };
export { providerStack };
