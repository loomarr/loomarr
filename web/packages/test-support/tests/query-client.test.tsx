// @vitest-environment jsdom

import { Text } from "@loomarr/design-system";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, it } from "vitest";

import { cleanup, createTestQueryClient, renderUi, screen, waitFor } from "../index";

afterEach(cleanup);

const failing = (calls: { count: number }) => () => {
  calls.count += 1;
  return Promise.reject(new Error("boom"));
};

describe("createTestQueryClient", () => {
  it("does not retry a failing query", async () => {
    const calls = { count: 0 };
    const client = createTestQueryClient();
    await client.fetchQuery({ queryKey: ["q"], queryFn: failing(calls) }).catch(() => undefined);
    expect(calls.count).toBe(1);
  });

  it("does not retry a failing mutation", async () => {
    const calls = { count: 0 };
    const client = createTestQueryClient();
    await client
      .getMutationCache()
      .build(client, { mutationFn: failing(calls) })
      .execute(undefined)
      .catch(() => undefined);
    expect(calls.count).toBe(1);
  });

  it("merges the caller's options over the defaults", () => {
    const client = createTestQueryClient({
      defaultOptions: { queries: { staleTime: 60_000 }, mutations: { retry: 2 } },
    });
    expect(client.getDefaultOptions().queries).toEqual({ retry: false, staleTime: 60_000 });
    expect(client.getDefaultOptions().mutations).toEqual({ retry: 2 });
  });

  it("hands each call its own cache", () => {
    const first = createTestQueryClient();
    const second = createTestQueryClient();
    first.setQueryData(["k"], 1);
    expect(second.getQueryData(["k"])).toBeUndefined();
  });
});

const Reader = ({ queryKey }: { queryKey: string[] }) => {
  const { data } = useQuery<string>({ queryKey, queryFn: () => Promise.resolve("fetched") });
  return <Text textRole="body">{data ?? "loading"}</Text>;
};

describe("renderUi's query client", () => {
  it("reads data seeded into the client it returns", () => {
    const { queryClient } = renderUi(<Reader queryKey={["seeded"]} />);
    expect(screen.getByText("loading")).toBeTruthy();
    cleanup();

    const seeded = createTestQueryClient();
    seeded.setQueryData(["seeded"], "from cache");
    renderUi(<Reader queryKey={["seeded"]} />, { queryClient: seeded });
    expect(screen.getByText("from cache")).toBeTruthy();
    expect(queryClient).not.toBe(seeded);
  });

  it("mounts with the client the caller gives and returns that same client", () => {
    const given = createTestQueryClient();
    const { queryClient } = renderUi(<Text textRole="body">given</Text>, { queryClient: given });
    expect(queryClient).toBe(given);
  });

  it("returns the cache the tree filled, for inspection", async () => {
    const { queryClient } = renderUi(<Reader queryKey={["fills"]} />);
    await waitFor(() => expect(queryClient.getQueryData(["fills"])).toBe("fetched"));
    expect(screen.getByText("fetched")).toBeTruthy();
  });

  it("gives each render its own client unless one is passed", () => {
    const first = renderUi(<Text textRole="body">a</Text>).queryClient;
    cleanup();
    const second = renderUi(<Text textRole="body">b</Text>).queryClient;
    expect(first).not.toBe(second);
  });

  it("shares the client with a mutation and a hook in the tree", async () => {
    const Writer = () => {
      const client = useQueryClient();
      const { mutate, isError } = useMutation({
        mutationFn: () => Promise.reject(new Error("no")),
        onSettled: () => client.setQueryData(["settled"], true),
      });
      return (
        <button type="button" onClick={() => mutate()}>
          {isError ? "failed" : "go"}
        </button>
      );
    };
    const { queryClient } = renderUi(<Writer />);
    screen.getByText("go").click();
    await waitFor(() => expect(screen.getByText("failed")).toBeTruthy());
    expect(queryClient.getQueryData(["settled"])).toBe(true);
  });
});
