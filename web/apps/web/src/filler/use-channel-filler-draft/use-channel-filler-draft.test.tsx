import type { ChannelPolicy, PreviewDraftPodsOutputBody } from "@loomarr/api";
import {
  getGetChannelMockHandler,
  getPreviewDraftChannelPodsMockHandler,
  getUpdateChannelMockHandler,
} from "@loomarr/api/msw";
import { createTestQueryClient } from "@loomarr/test-support";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { eraDates } from "@/lib/era-dates";
import { PREVIEW_DEBOUNCE_MS } from "@/lib/preview-debounce";
import { channel } from "@/test/fixtures/channels";
import { DEFAULT_ROLES } from "@/test/fixtures/filler";
import { server } from "@/test/msw/server";
import { canonicalize, useChannelFillerDraft } from "./use-channel-filler-draft";

const makeWrapper = () => {
  const client = createTestQueryClient();
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
};

// ⚠ The DRAFT preview carries its own coverage since V51f — one selection answers both the pod
// and the meter, so the two describe the same thing during an edit.
const previewBody: PreviewDraftPodsOutputBody = {
  coverage: {
    level: "exact",
    total: 1,
    rungs: [{ level: "exact", clips: 1 }],
    geography: { country: "", place: "" },
    language: "",
    undeterminedLanguage: 0,
    defaultRoles: DEFAULT_ROLES,
    criteria: [
      { criterion: "era", clips: 1 },
      { criterion: "audience", clips: 1 },
      { criterion: "category", clips: 1 },
      { criterion: "role", clips: 1 },
      { criterion: "duration", clips: 1 },
      { criterion: "quality", clips: 1 },
    ],
  },
  entries: [
    {
      path: "p1.mp4",
      tunarrProgramId: "p1",
      name: "Ad",
      role: "commercial",
      durationMs: 30000,
      isFallbackCard: false,
    },
  ],
  totalMs: 30000,
  matchLevel: "exact",
};

// Records what the preview POST / apply PATCH sent, each from the resolver bound to its own route:
// POST …/pods/preview is the draft preview, PATCH …/channels/{id} is apply.
//
// ⚠ `previewStatus` stays HAND-WRITTEN, and it has to be: the spec declares errors via `default:`
// (RFC 7807) with no explicit 422, so orval generates nothing to fail with. The generated handler
// is skipped entirely in that mode rather than layered under a guard — there is only one request
// in flight and it is the one that must fail.
const stubDraft = (opts: { previewStatus?: number } = {}) => {
  const previews: unknown[] = [];
  const saves: unknown[] = [];

  server.use(
    opts.previewStatus
      ? http.post("*/v1/channels/:id/pods/preview", () =>
          HttpResponse.json({ title: "Unprocessable" }, { status: opts.previewStatus }),
        )
      : getPreviewDraftChannelPodsMockHandler(async ({ request }) => {
          previews.push(await request.json());
          return previewBody;
        }),
    // The channel writer reads the revision to save at.
    getGetChannelMockHandler(channel()),
    getUpdateChannelMockHandler(async ({ request }) => {
      saves.push(await request.json());
      return channel();
    }),
  );

  return { previews, saves };
};

const policy = (
  filler?: ChannelPolicy["filler"],
  breaksPerHour?: number,
  breakDuration?: string,
): ChannelPolicy => ({
  ordering: "shuffle",
  scope: { dates: eraDates({ from: 1990, to: 1999 }) },
  ...(filler ? { filler } : {}),
  ...(breaksPerHour !== undefined ? { breaksPerHour } : {}),
  ...(breakDuration !== undefined ? { breakDuration } : {}),
});

beforeEach(() => vi.useFakeTimers({ shouldAdvanceTime: true }));
afterEach(() => {
  // Unmount BEFORE flushing timers: a hook a synchronous test left mounted would otherwise fire
  // its debounced preview here, and that request would land in the NEXT test's handlers.
  cleanup();
  vi.runOnlyPendingTimers();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("canonicalize", () => {
  it("folds empty lists while preserving explicit-any as a distinct meaning", () => {
    expect(canonicalize({})).toBe(canonicalize({ categories: [], roles: [], pinned: [], excluded: [] }));
    expect(canonicalize({})).not.toBe(canonicalize({ audience: "", era: {} }));
  });
  it("is order-insensitive within a list (membership, not order, is identity)", () => {
    expect(canonicalize({ pinned: ["a", "b"] })).toBe(canonicalize({ pinned: ["b", "a"] }));
  });
  it("distinguishes a real difference", () => {
    expect(canonicalize({ audience: "kids" })).not.toBe(canonicalize({ audience: "family" }));
  });
});

describe("useChannelFillerDraft", () => {
  it("seeds the draft from policy.filler", () => {
    stubDraft();
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy({ audience: "kids" })), {
      wrapper: makeWrapper(),
    });
    expect(result.current.draft.audience).toBe("kids");
    expect(result.current.isDirty).toBe(false);
  });

  it("seeds the three-state break frequency and includes it in dirty/discard", () => {
    stubDraft();
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy(undefined, 3)), {
      wrapper: makeWrapper(),
    });
    expect(result.current.breaksPerHour).toBe(3);
    expect(result.current.isDirty).toBe(false);

    act(() => result.current.setBreaksPerHour(0));
    expect(result.current.isDirty).toBe(true);
    act(() => result.current.discard());
    expect(result.current.breaksPerHour).toBe(3);
    expect(result.current.isDirty).toBe(false);
  });

  it("does not reassemble the clip preview when only break frequency changes", async () => {
    const { previews } = stubDraft();
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy()), {
      wrapper: makeWrapper(),
    });
    await act(async () => vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS));
    await waitFor(() => expect(previews).toHaveLength(1));

    act(() => result.current.setBreaksPerHour(0));
    await act(async () => vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS));
    expect(previews).toHaveLength(1);
  });

  it("reassembles when break length changes and includes it in apply/discard", async () => {
    const { previews, saves } = stubDraft();
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy(undefined, 4, "5m")), {
      wrapper: makeWrapper(),
    });
    await act(async () => vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS));
    await waitFor(() => expect(previews).toHaveLength(1));

    act(() => result.current.setBreakDuration("90s"));
    expect(result.current.isDirty).toBe(true);
    await act(async () => vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS));
    await waitFor(() => expect(previews).toHaveLength(2));
    expect(previews.at(-1)).toMatchObject({ breakDuration: "90s" });

    act(() => result.current.apply());
    await waitFor(() => expect(saves).toHaveLength(1));
    expect(saves[0]).toMatchObject({ policy: { breakDuration: "90s" } });

    act(() => result.current.discard());
    expect(result.current.breakDuration).toBe("5m");
    expect(result.current.isDirty).toBe(false);
  });

  it("fires a debounced preview POST with the canonical draft, and renders its result", async () => {
    const { previews } = stubDraft();
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy()), {
      wrapper: makeWrapper(),
    });

    // Edit the draft; the POST must NOT fire until the debounce elapses.
    act(() => result.current.setDraft({ audience: "kids", categories: ["toys"] }));
    expect(previews).toHaveLength(0);

    await act(async () => {
      vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS);
    });

    await waitFor(() => expect(result.current.preview?.entries).toHaveLength(1));
    expect(previews.at(-1)).toMatchObject({ filler: { audience: "kids", categories: ["toys"] } });
  });

  it("preserves explicit-any in preview and apply", async () => {
    const { previews, saves } = stubDraft();
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy()), {
      wrapper: makeWrapper(),
    });

    act(() => result.current.setDraft({ era: {} }));
    expect(result.current.isDirty).toBe(true);
    await act(async () => vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS));
    await waitFor(() => expect(previews.at(-1)).toMatchObject({ filler: { era: {} } }));

    act(() => result.current.apply());
    await waitFor(() => expect(saves.at(-1)).toMatchObject({ policy: { filler: { era: {} } } }));
  });

  it("uses the same normalized date windows and geography for preview and apply", async () => {
    const { previews, saves } = stubDraft();
    const draft = {
      eraWindows: [
        { from: 2005, to: 2009 },
        { from: 1990, to: 1999 },
      ],
      geography: { country: "US", place: "5128581" },
    };
    const selection = {
      eraWindows: [
        { from: 1990, to: 1999 },
        { from: 2005, to: 2009 },
      ],
      geography: { country: "US", place: "5128581" },
    };
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy()), {
      wrapper: makeWrapper(),
    });

    act(() => result.current.setDraft(draft));
    expect(result.current.isDirty).toBe(true);
    await act(async () => vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS));
    await waitFor(() => expect(previews.at(-1)).toMatchObject({ filler: selection }));

    act(() => result.current.apply());
    await waitFor(() => expect(saves.at(-1)).toMatchObject({ policy: { filler: selection } }));
  });

  it("coalesces a burst of edits into a single preview POST", async () => {
    const { previews } = stubDraft();
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy()), {
      wrapper: makeWrapper(),
    });

    act(() => result.current.setDraft({ audience: "kids" }));
    act(() => result.current.setDraft({ audience: "family" }));
    act(() => result.current.setDraft({ audience: "general" }));
    await act(async () => {
      vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS);
    });

    // The initial mount preview (empty draft) plus exactly one for the settled burst.
    await waitFor(() => expect(previews.at(-1)).toMatchObject({ filler: { audience: "general" } }));
    // Three rapid edits collapsed — not three separate POSTs for them.
    expect(previews.filter((p) => (p as { filler: { audience?: string } }).filler.audience).length).toBe(1);
  });

  it("flips isDirty when the draft diverges and back when it matches saved", () => {
    stubDraft();
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy({ audience: "kids" })), {
      wrapper: makeWrapper(),
    });
    expect(result.current.isDirty).toBe(false);
    act(() => result.current.setDraft({ audience: "family" }));
    expect(result.current.isDirty).toBe(true);
    act(() => result.current.setDraft({ audience: "kids" }));
    expect(result.current.isDirty).toBe(false);
  });

  it("apply PATCHes the draft MERGED onto the rest of the saved policy", async () => {
    const { saves } = stubDraft();
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy({ audience: "kids" })), {
      wrapper: makeWrapper(),
    });
    act(() => result.current.setDraft({ audience: "family", pinned: ["p9"] }));
    act(() => result.current.apply());

    // ⚠ Was `calls.some(c => c.method === "PATCH")`, satisfied by a PATCH to anything.
    await waitFor(() => expect(saves).toHaveLength(1));
    // The filler is the new draft…
    expect(saves[0]).toMatchObject({ policy: { filler: { audience: "family", pinned: ["p9"] } } });
    // …and the rest of the policy is carried, not wiped (PATCH replaces policy whole).
    expect(saves[0]).toMatchObject({
      policy: { ordering: "shuffle", scope: { dates: { seriesAiring: [{ from: 1990 }] } } },
    });
  });

  it("apply can disable breaks or clear an override back to inherited", async () => {
    const { saves } = stubDraft();
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy(undefined, 4)), {
      wrapper: makeWrapper(),
    });

    act(() => result.current.setBreaksPerHour(0));
    act(() => result.current.apply());
    await waitFor(() => expect(saves).toHaveLength(1));
    expect(saves[0]).toMatchObject({ policy: { breaksPerHour: 0 } });

    act(() => result.current.setBreaksPerHour(undefined));
    act(() => result.current.apply());
    await waitFor(() => expect(saves).toHaveLength(2));
    expect((saves[1] as { policy: Record<string, unknown> }).policy).not.toHaveProperty("breaksPerHour");
  });

  it("discard resets the draft to saved", () => {
    stubDraft();
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy({ audience: "kids" })), {
      wrapper: makeWrapper(),
    });
    act(() => result.current.setDraft({ audience: "late_night" }));
    expect(result.current.isDirty).toBe(true);
    act(() => result.current.discard());
    expect(result.current.draft.audience).toBe("kids");
    expect(result.current.isDirty).toBe(false);
  });

  it("surfaces a preview failure instead of an empty timeline", async () => {
    stubDraft({ previewStatus: 422 });
    const { result } = renderHook(() => useChannelFillerDraft("ch-1", policy()), {
      wrapper: makeWrapper(),
    });
    act(() => result.current.setDraft({ audience: "kids" }));
    await act(async () => {
      vi.advanceTimersByTime(PREVIEW_DEBOUNCE_MS);
    });
    await waitFor(() => expect(result.current.previewError).toBeDefined());
  });
});
