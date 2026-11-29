import { getListFillerProvidersMockHandler } from "@loomarr/api/msw";
import { renderUi } from "@loomarr/test-support";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createRef } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fillerProviders, fillerSource } from "@/test/fixtures/filler";
import { server } from "@/test/msw/server";
import type { SourceActions } from "../use-source-actions";
import { SourceDetailSheet } from "./source-detail-sheet";

const actions = {
  error: undefined,
  fetchSource: { pending: false, error: null, run: vi.fn() },
  updating: false,
  removing: false,
  updateSource: vi.fn(),
  removeSource: vi.fn(),
} as unknown as SourceActions;

const renderSheet = (source?: ReturnType<typeof fillerSource>, onClose = vi.fn()) =>
  renderUi(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <SourceDetailSheet source={source} actions={actions} finalFocus={createRef()} onClose={onClose} />
    </QueryClientProvider>,
  );

beforeEach(() => {
  server.use(getListFillerProvidersMockHandler({ providers: fillerProviders }));
});

describe("SourceDetailSheet", () => {
  it("stays closed without a source", () => {
    renderSheet();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("opens on a source with its title, kind and status", async () => {
    renderSheet(fillerSource({ id: "library:ads", kind: "library", target: "Ads" }));

    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Ads");
    await screen.findByText("Media server library");
    expect(screen.getByRole("heading", { name: "Ready" })).toBeVisible();
  });

  it("describes a source in the words its provider gave", async () => {
    server.use(
      getListFillerProvidersMockHandler({
        providers: [
          ...fillerProviders,
          {
            id: "thirdparty",
            label: "Third Party",
            sourceNoun: "Third Party feed",
            fetched: true,
            listable: true,
            searchable: false,
            discoverable: false,
            openSearchable: false,
            addable: true,
          },
        ],
      }),
    );
    renderSheet(fillerSource({ id: "thirdparty:one", kind: "thirdparty", target: "One" }));
    expect(await screen.findByText("Third Party feed")).toBeVisible();
  });

  it("calls the drop-in folder by its own name", async () => {
    renderSheet(fillerSource({ id: "folder", kind: "folder", target: "/data/filler" }));
    expect(await screen.findByRole("heading", { name: "Drop folder" })).toBeVisible();
  });

  it("asks to close when the drawer is dismissed", async () => {
    const onClose = vi.fn();
    renderSheet(fillerSource(), onClose);
    await screen.findByRole("dialog");

    await userEvent.keyboard("{Escape}");

    expect(onClose).toHaveBeenCalled();
  });
});
