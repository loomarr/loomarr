import { createTestQueryClient } from "@loomarr/test-support";
import { QueryClientProvider } from "@tanstack/react-query";
import { renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";
import { useMovieCollections } from "./use-movie-collections";

describe("useMovieCollections", () => {
  it("passes the caller's collections through without looking any up", () => {
    const client = createTestQueryClient();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const supplied = [{ tmdbId: 90000007, name: "Supplied Collection", members: [] }];
    const { result } = renderHook(
      () =>
        useMovieCollections({
          visible: [{ name: "Lemon Tree Heist", mediaType: "movie", tmdbId: 90000001, inLibrary: true }],
          editable: true,
          injected: true,
          collections: supplied,
          loading: true,
          incomplete: false,
        }),
      { wrapper },
    );
    expect(client.isFetching()).toBe(0);
    expect(result.current).toEqual({ collections: supplied, loading: true, incomplete: false });
  });
});
