import * as authApi from "@loomarr/api/endpoints/auth";
import * as dashboardApi from "@loomarr/api/endpoints/dashboard";
import * as diagnosticsApi from "@loomarr/api/endpoints/diagnostics";
import * as invitationsApi from "@loomarr/api/endpoints/invitations";
import * as libraryApi from "@loomarr/api/endpoints/library";
import * as usersApi from "@loomarr/api/endpoints/users";
import {
  EVENT_INVALIDATIONS,
  EVENT_TYPES,
  type EventHandlers,
  type EventPayloads,
  type EventType,
  eventHandlerName,
} from "@loomarr/core/events";
import { createTestQueryClient } from "@loomarr/test-support";
import { QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { eventFrames } from "@/test/event-frames";
import { FakeEventSource } from "@/test/fake-event-source";
import { LoomarrEventsProvider, useLoomarrEventListener } from "./events-provider";

// THE STREAM MUST DELIVER EVERY FRAME TYPE THE SPEC DECLARES.
//
// The omission this guards is invisible to TypeScript at the handler level: every `EventHandlers`
// key is optional, so a hand-written subscribe list that forgets one frame type-checks. That is how
// `database` went dead (no listener ever fired, so the migration page's progress never moved) and
// how `filler_ingest` was dropped before it. The type list now comes from the generated spec, so
// this test drives the real stream — a fake EventSource emitting one frame of EVERY type — rather
// than reading source, and fails if any type reaches no listener or invalidates the wrong queries.

// The frames whose invalidation is conditional on the payload are sent in the state that
// invalidates; every other frame invalidates unconditionally.
const PAYLOADS: Partial<EventPayloads> = {
  filler_ingest: { ...eventFrames.filler_ingest, status: "success" },
  filler_clip: { ...eventFrames.filler_clip, disposition: "complete" },
  library_scan: { ...eventFrames.library_scan, step: "idle" },
  llm_pull: { ...eventFrames.llm_pull, status: "success" },
};
const payloadFor = (type: EventType): unknown => PAYLOADS[type] ?? eventFrames[type];

const Listener = ({ handlers }: { handlers: EventHandlers }) => {
  useLoomarrEventListener(handlers);
  return null;
};

const mount = (children: ReactNode) => {
  const queryClient = createTestQueryClient();
  render(
    <QueryClientProvider client={queryClient}>
      <LoomarrEventsProvider>{children}</LoomarrEventsProvider>
    </QueryClientProvider>,
  );
  const stream = FakeEventSource.instances[0];
  if (!stream) throw new Error("the provider did not open an event stream");
  return { queryClient, stream };
};

describe("LoomarrEventsProvider", () => {
  it("opens one stream and subscribes to every frame type the spec declares", () => {
    const { stream } = mount(null);
    expect(FakeEventSource.instances).toHaveLength(1);
    // The type list and the invalidation table are one source: nothing can be listed in one
    // and left out of the other.
    expect(EVENT_TYPES).toEqual(Object.keys(EVENT_INVALIDATIONS));
    expect(EVENT_TYPES).toContain("database");
    // Beside the frames, the stream hears its own "open" (first or after a drop) and "error" (a source closed
    // for good, which it replaces).
    const lifecycle = ["error", "open"];
    const subscribed = stream.subscribedTypes();
    expect(subscribed.filter((type) => !lifecycle.includes(type)).sort()).toEqual([...EVENT_TYPES].sort());
    expect(subscribed).toEqual(expect.arrayContaining(lifecycle));
  });

  it.each(EVENT_TYPES)("fires a component's handler for a %s frame", (type) => {
    const handler = vi.fn();
    const handlers: EventHandlers = { [eventHandlerName(type)]: handler };
    const { stream } = mount(<Listener handlers={handlers} />);

    stream.emit(type, payloadFor(type));

    expect(handler).toHaveBeenCalledExactlyOnceWith(payloadFor(type));
  });

  it("delivers a frame to every mounted listener and only the matching handler", () => {
    const first = vi.fn();
    const second = vi.fn();
    const other = vi.fn();
    const { stream } = mount(
      <>
        <Listener handlers={{ onDatabase: first }} />
        <Listener handlers={{ onDatabase: second, onJob: other }} />
      </>,
    );

    stream.emit("database", eventFrames.database);

    expect(first).toHaveBeenCalledOnce();
    expect(second).toHaveBeenCalledOnce();
    expect(other).not.toHaveBeenCalled();
  });

  it("stops delivering to a listener once it unmounts", () => {
    const handler = vi.fn();
    const queryClient = createTestQueryClient();
    const tree = (withListener: boolean) => (
      <QueryClientProvider client={queryClient}>
        <LoomarrEventsProvider>
          {withListener && <Listener handlers={{ onJob: handler }} />}
        </LoomarrEventsProvider>
      </QueryClientProvider>
    );
    const view = render(tree(true));
    const stream = FakeEventSource.instances[0];
    view.rerender(tree(false));

    stream?.emit("job", eventFrames.job);

    expect(handler).not.toHaveBeenCalled();
  });

  it.each(EVENT_TYPES)("invalidates the %s table prefixes and nothing else", async (type) => {
    const { queryClient, stream } = mount(null);
    const { prefixes } = EVENT_INVALIDATIONS[type];
    const unrelated = ["/v1/unrelated"] as const;
    for (const prefix of prefixes) queryClient.setQueryData([`${prefix}/seed`], "seed");
    queryClient.setQueryData([...unrelated], "seed");

    stream.emit(type, payloadFor(type));

    for (const prefix of prefixes) {
      expect(queryClient.getQueryState([`${prefix}/seed`])?.isInvalidated, `${type} → ${prefix}`).toBe(true);
    }
    expect(queryClient.getQueryState([...unrelated])?.isInvalidated).toBe(false);
  });

  it("invalidates the channel and guide prefixes on a channel frame", () => {
    const { queryClient, stream } = mount(null);
    // A prefetched neighbour window and a per-channel read both live under these prefixes.
    queryClient.setQueryData(["/v1/guide", { from: 1, to: 2 }], "guide");
    queryClient.setQueryData(["/v1/guide", { from: 3, to: 4 }], "neighbour");
    for (const suffix of ["now-next", "c1", "c1/pods", "c1/upcoming", "c1/cycle"]) {
      queryClient.setQueryData([`/v1/channels/${suffix}`], suffix);
    }

    stream.emit("channel", eventFrames.channel);

    for (const q of queryClient.getQueryCache().getAll()) {
      expect(q.state.isInvalidated, JSON.stringify(q.queryKey)).toBe(true);
    }
  });

  it("refetches the LLM reads only once a download ends", () => {
    const { queryClient, stream } = mount(null);
    queryClient.setQueryData(["/v1/system/llm/models"], "models");

    stream.emit("llm_pull", eventFrames.llm_pull);
    expect(queryClient.getQueryState(["/v1/system/llm/models"])?.isInvalidated).toBe(false);

    stream.emit("llm_pull", { ...eventFrames.llm_pull, status: "error" });
    expect(queryClient.getQueryState(["/v1/system/llm/models"])?.isInvalidated).toBe(true);
  });

  // Each read is seeded under the key its screen builds, so a screen keyed some other way would
  // be left out here as it would be live (#3352).
  it.each([
    ["viewing", [dashboardApi.getHouseholdViewingQueryKey()]],
    [
      "access",
      [
        usersApi.getListUsersQueryKey(),
        invitationsApi.getListInvitationsQueryKey(),
        authApi.getDeviceListQueryKey(),
      ],
    ],
    [
      "diagnostic_events",
      [
        [...diagnosticsApi.getListDiagnosticEventsQueryKey(), { filters: { range: "1h" }, cursor: "c" }],
        diagnosticsApi.getGetDiagnosticVerboseCaptureQueryKey(),
        diagnosticsApi.getListClientCrashesQueryKey(),
      ],
    ],
    [
      "diagnostic_processes",
      [
        [...diagnosticsApi.getListDiagnosticProcessesQueryKey(), { range: "1h", cursor: undefined }],
        diagnosticsApi.getGetDiagnosticProcessQueryKey("run-1"),
        diagnosticsApi.getGetDiagnosticProcessOutputQueryKey("run-1"),
      ],
    ],
    ["health", [diagnosticsApi.getListStartupReportsQueryKey()]],
    [
      "library_titles",
      [libraryApi.getListCollectionsQueryKey(), libraryApi.getListLibraryCollectionsQueryKey()],
    ],
  ] as const)("a %s frame reads its screens again", (type, keys) => {
    const { queryClient, stream } = mount(null);
    const unrelated = ["/v1/channels"];
    queryClient.setQueryData(unrelated, "channels");
    for (const key of keys) queryClient.setQueryData([...key], "seeded");

    stream.emit(type, payloadFor(type));

    for (const key of keys) {
      expect(queryClient.getQueryState([...key])?.isInvalidated, JSON.stringify(key)).toBe(true);
    }
    expect(queryClient.getQueryState(unrelated)?.isInvalidated).toBe(false);
  });

  it("holds back the conditional frames until their terminal state", () => {
    const { queryClient, stream } = mount(null);
    queryClient.setQueryData(["/v1/filler/incoming"], "incoming");

    stream.emit("filler_ingest", eventFrames.filler_ingest);
    stream.emit("filler_clip", eventFrames.filler_clip);
    expect(queryClient.getQueryState(["/v1/filler/incoming"])?.isInvalidated).toBe(false);

    stream.emit("filler_clip", { ...eventFrames.filler_clip, disposition: "complete" });
    expect(queryClient.getQueryState(["/v1/filler/incoming"])?.isInvalidated).toBe(true);
  });
});
