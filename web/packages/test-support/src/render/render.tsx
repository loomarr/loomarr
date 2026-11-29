import { LoomarrProvider, type LoomarrTheme } from "@loomarr/design-system";
import { type RenderOptions, type RenderResult, render } from "@testing-library/react";
import { Fragment, type PropsWithChildren, type ReactNode } from "react";

type RenderUiOptions = RenderOptions & { theme?: LoomarrTheme };

/**
 * Mounts a node inside LoomarrProvider (dark unless asked), taking Testing Library's render
 * options. A caller's `wrapper` goes inside the provider. Both are wrappers, so `rerender` keeps
 * them. Where vitest globals are off, Testing Library does not unmount by itself, so those suites
 * call `cleanup` in `afterEach`.
 */
const renderUi = (
  node: ReactNode,
  { theme = "dark", wrapper: Wrapper = Fragment, ...options }: RenderUiOptions = {},
): RenderResult =>
  render(node, {
    ...options,
    wrapper: ({ children }: PropsWithChildren) => (
      <LoomarrProvider theme={theme}>
        <Wrapper>{children}</Wrapper>
      </LoomarrProvider>
    ),
  });

export { cleanup } from "@testing-library/react";
export type { RenderUiOptions };
export { renderUi };
