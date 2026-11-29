import {
  getHouseholdMockHandler,
  getLibraryStatusMockHandler,
  getListCollectionsMockHandler,
  getListLibraryFacetsMockHandler,
  getListLibraryGenresMockHandler,
  getListLibraryItemsMockHandler,
  getListLibraryNeedsMockHandler,
  getMeMockHandler,
} from "@loomarr/api/msw";
import { renderUi } from "@loomarr/test-support";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
  useSearch,
} from "@tanstack/react-router";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { libraryStatus } from "@/test/fixtures/library";
import { me } from "@/test/fixtures/users";
import { server } from "@/test/msw/server";
import { LibraryPage } from "./library-page";

const view = vi.hoisted(() => ({ width: 1440 }));
vi.mock("react-native", async (importOriginal) => {
  const actual = await importOriginal<typeof import("react-native")>();
  return { ...actual, useWindowDimensions: () => ({ ...actual.useWindowDimensions(), width: view.width }) };
});

// The two routes the tabs move between, each building its own page as the app's routes do.
const renderTabs = () => {
  server.use(
    getMeMockHandler(me()),
    getHouseholdMockHandler({ timeZone: "" }),
    getListLibraryGenresMockHandler({ genres: [] }),
    getListLibraryFacetsMockHandler({ studios: [], audio: [], subtitles: [], hdr: [], uhd: 0, hdrAny: 0 }),
    getListLibraryNeedsMockHandler({ needs: [], orders: [], problems: [] }),
    getLibraryStatusMockHandler(libraryStatus()),
    getListLibraryItemsMockHandler({ items: [], total: 0 }),
    getListCollectionsMockHandler({ collections: [], sets: [] }),
  );
  const root = createRootRoute({ component: Outlet });
  const Wall = () => {
    const search = useSearch({ strict: false }) as { kind?: "series" };
    return <LibraryPage filter={search.kind ?? "all"} search="" />;
  };
  const wall = createRoute({ getParentRoute: () => root, path: "/library", component: Wall });
  const collections = createRoute({
    getParentRoute: () => root,
    path: "/library/collections",
    component: () => <LibraryPage filter="collections" search="" view="collections" />,
  });
  const router = createRouter({
    routeTree: root.addChildren([wall, collections]),
    history: createMemoryHistory({ initialEntries: ["/library?kind=series"] }),
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  renderUi(
    <QueryClientProvider client={client}>
      <RouterProvider router={router as never} />
    </QueryClientProvider>,
  );
  return router;
};

const tab = (name: string) => screen.getByRole("tab", { name: new RegExp(`^${name}`) });

describe("LibraryPage's tabs across the Collections route", () => {
  it.each([1440, 390])("keep keyboard focus on the chosen tab, %ipx wide", async (width) => {
    view.width = width;
    const router = renderTabs();
    await screen.findByRole("tablist", { name: "What to show" });
    act(() => tab("Shows").focus());
    for (const [key, name, path] of [
      ["{ArrowRight}", "Collections", "/library/collections"],
      ["{ArrowLeft}", "Shows", "/library"],
    ] as const) {
      await userEvent.keyboard(key);
      await waitFor(() => {
        expect(router.state.location.pathname).toBe(path);
        expect(tab(name)).toHaveAttribute("aria-selected", "true");
        expect(document.activeElement).toBe(tab(name));
      });
    }
  });

  // The keyed change's signal is spent once: Back, or a later visit, builds the page without it.
  it("do not take focus again on Back after a keyed change, and keep one Back step", async () => {
    view.width = 1440;
    const router = renderTabs();
    await screen.findByRole("tablist", { name: "What to show" });
    act(() => tab("Shows").focus());
    await userEvent.keyboard("{ArrowRight}");
    await waitFor(() => expect(document.activeElement).toBe(tab("Collections")));

    // Focus moves elsewhere, the page is left for another and then returned to.
    act(() => (document.activeElement as HTMLElement | null)?.blur());
    await act(async () => {
      await router.navigate({ to: "/library", search: { kind: "series" } as never });
    });
    await waitFor(() => expect(tab("Shows")).toHaveAttribute("aria-selected", "true"));
    expect(tab("Shows")).not.toHaveFocus();
    // The keyed change replaced its entry, so the history holds only the visits made by navigation.
    expect(router.history.length).toBe(2);
  });

  it("do not take focus after a pointer click", async () => {
    view.width = 1440;
    const router = renderTabs();
    await screen.findByRole("tablist", { name: "What to show" });
    await userEvent.click(tab("Collections"));
    await screen.findByText("No collections yet");
    expect(router.state.location.pathname).toBe("/library/collections");
    expect(tab("Collections")).not.toHaveFocus();
  });
});

const alpha = { id: "90000001", kind: "movie" as const, name: "Alpha", year: 2001, ready: true };

// A title's card is the router's own link, so it is driven by a real router here.
describe("LibraryPage's cards", () => {
  it("are links to the title's page, which a plain click follows in the app", async () => {
    server.use(
      getMeMockHandler(me()),
      getHouseholdMockHandler({ timeZone: "" }),
      getListLibraryGenresMockHandler({ genres: [] }),
      getListLibraryFacetsMockHandler({ studios: [], audio: [], subtitles: [], hdr: [], uhd: 0, hdrAny: 0 }),
      getListLibraryNeedsMockHandler({ needs: [], orders: [], problems: [] }),
      getLibraryStatusMockHandler(libraryStatus()),
      getListLibraryItemsMockHandler({ items: [alpha], total: 1 }),
    );
    const root = createRootRoute({ component: Outlet });
    const wall = createRoute({
      getParentRoute: () => root,
      path: "/library",
      component: () => <LibraryPage filter="all" search="" />,
    });
    const title = createRoute({
      getParentRoute: () => root,
      path: "/library/$id",
      component: () => <p>the title's page</p>,
    });
    const router = createRouter({
      routeTree: root.addChildren([wall, title]),
      history: createMemoryHistory({ initialEntries: ["/library"] }),
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderUi(
      <QueryClientProvider client={client}>
        <RouterProvider router={router as never} />
      </QueryClientProvider>,
    );

    const card = await screen.findByRole("link", { name: /^Alpha/ });
    expect(card).toHaveAttribute("href", "/library/90000001");
    await userEvent.click(card);
    expect(await screen.findByText("the title's page")).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/library/90000001");
  });
});
