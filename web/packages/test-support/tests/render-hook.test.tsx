// @vitest-environment jsdom

import { Text } from "@loomarr/design-system";
import { QueryClientProvider, useQueryClient } from "@tanstack/react-query";
import type { PropsWithChildren } from "react";
import { createContext, useContext } from "react";
import { afterEach, describe, expect, it } from "vitest";

import { cleanup, createTestQueryClient, renderHookUi, screen } from "../index";

afterEach(cleanup);

const Marker = createContext("none");

describe("renderHookUi", () => {
  it("gives the hook a fresh client, returned on the result", () => {
    const { result, queryClient } = renderHookUi(() => useQueryClient());
    expect(result.current).toBe(queryClient);
  });

  it("gives the hook the client the caller passes", () => {
    const queryClient = createTestQueryClient();
    const seen = renderHookUi(() => useQueryClient(), { queryClient });
    expect(seen.result.current).toBe(queryClient);
    expect(seen.queryClient).toBe(queryClient);
  });

  it("puts a caller's wrapper inside both providers", () => {
    const wrapper = ({ children }: PropsWithChildren) => (
      <Marker.Provider value="inner">{children}</Marker.Provider>
    );
    const { result, queryClient } = renderHookUi(
      () => ({ client: useQueryClient(), marker: useContext(Marker) }),
      {
        wrapper,
      },
    );
    expect(result.current.marker).toBe("inner");
    expect(result.current.client).toBe(queryClient);
  });

  it("lets a wrapper's own QueryClientProvider override the client", () => {
    const inner = createTestQueryClient();
    const wrapper = ({ children }: PropsWithChildren) => (
      <QueryClientProvider client={inner}>{children}</QueryClientProvider>
    );
    const { result, queryClient } = renderHookUi(() => useQueryClient(), { wrapper });
    expect(result.current).toBe(inner);
    expect(result.current).not.toBe(queryClient);
  });

  it("keeps the providers and the wrapper across a rerender", () => {
    const wrapper = ({ children }: PropsWithChildren) => (
      <Marker.Provider value="inner">{children}</Marker.Provider>
    );
    const { result, rerender, queryClient } = renderHookUi(
      ({ n }: { n: number }) => ({ n, client: useQueryClient(), marker: useContext(Marker) }),
      { wrapper, initialProps: { n: 1 } },
    );
    rerender({ n: 2 });
    expect(result.current.n).toBe(2);
    expect(result.current.marker).toBe("inner");
    // Identity, not equality: two fresh test clients compare equal field by field.
    expect(result.current.client).toBe(queryClient);
  });

  it("mounts the wrapper under the theme the caller asks for", () => {
    const wrapper = ({ children }: PropsWithChildren) => (
      <section aria-label="wrapped">
        <Text textRole="body">frame</Text>
        {children}
      </section>
    );
    renderHookUi(() => null, { theme: "light", wrapper });
    expect(screen.getByRole("region", { name: "wrapped" }).closest(".t_light")).not.toBeNull();
  });
});
