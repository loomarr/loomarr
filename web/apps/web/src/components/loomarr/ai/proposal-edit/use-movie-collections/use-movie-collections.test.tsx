import { renderHookUi } from "@loomarr/test-support";
import { describe, expect, it } from "vitest";
import { useMovieCollections } from "./use-movie-collections";

describe("useMovieCollections", () => {
  it("passes the caller's collections through without looking any up", () => {
    const supplied = [{ tmdbId: 90000007, name: "Supplied Collection", members: [] }];
    const { result, queryClient } = renderHookUi(() =>
      useMovieCollections({
        visible: [{ name: "Lemon Tree Heist", mediaType: "movie", tmdbId: 90000001, inLibrary: true }],
        editable: true,
        injected: true,
        collections: supplied,
        loading: true,
        incomplete: false,
      }),
    );
    expect(queryClient.isFetching()).toBe(0);
    expect(result.current).toEqual({ collections: supplied, loading: true, incomplete: false });
  });
});
