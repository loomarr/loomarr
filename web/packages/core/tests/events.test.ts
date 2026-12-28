import { QueryClient } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  browserEventStreamFactory,
  EVENT_INVALIDATIONS,
  EVENT_TYPES,
  type EventStreamMessage,
  invalidateByPrefix,
  invalidateForFrame,
  invalidateMissedFrames,
  invalidateSettings,
  isFrameFed,
  openEventStream,
  openFrameStream,
} from "../events";

describe("invalidateByPrefix", () => {
  it("invalidates only queries whose URL key matches the prefix", async () => {
    const qc = new QueryClient();
    // Seed three cached queries keyed like orval's fetch client ([url, params]).
    await qc.prefetchQuery({ queryKey: ["/v1/titles", { state: "wanted" }], queryFn: () => "t" });
    await qc.prefetchQuery({ queryKey: ["/v1/channels"], queryFn: () => "c" });

    invalidateByPrefix(qc, "/v1/titles");

    const titles = qc.getQueryState(["/v1/titles", { state: "wanted" }]);
    const channels = qc.getQueryState(["/v1/channels"]);
    expect(titles?.isInvalidated).toBe(true);
    expect(channels?.isInvalidated).toBe(false);
  });
});

describe("the frame-to-query map", () => {
  // Each frame type, the URLs its frame keeps current (trusted forever), and what it invalidates.
  it.each([
    ["title", ["/v1/titles", "/v1/titles/abc", "/v1/proposals", "/v1/proposals/7"]],
    ["channel", ["/v1/channels", "/v1/channels/9"]],
    ["job", ["/v1/jobs"]],
    ["activity", ["/v1/activity"]],
    ["health", ["/v1/diagnostics/health"]],
    ["settings", ["/v1/settings", "/v1/settings/some.key", "/v1/setup"]],
    ["library_scan", ["/v1/library/status"]],
    ["library_titles", ["/v1/library/items", "/v1/library/items/3", "/v1/library/needs"]],
  ] as const)("a %s frame feeds %j", (type, urls) => {
    for (const url of urls) {
      expect(isFrameFed([url, { page: 1 }])).toBe(true);
      // The frame invalidates what it feeds, or the read would be trusted and never refreshed.
      expect(
        EVENT_INVALIDATIONS[type].prefixes.some((prefix) => url.startsWith(prefix)),
        `${type} frame must invalidate ${url}`,
      ).toBe(true);
    }
  });

  // The library's status counts the channels waiting for their files, which a channel coming back
  // on air changes.
  it("reads the library's status again when a channel changes", () => {
    expect(EVENT_INVALIDATIONS.channel.prefixes).toContain("/v1/library/status");
  });

  // The genre filter's counts move with the titles, so a titles frame reads them again too.
  it("reads the genres again when the Library's titles change", () => {
    expect(EVENT_INVALIDATIONS.library_titles.prefixes).toContain("/v1/library/genres");
  });

  // So do the other filters' counts and the people the titles credit, one person's page included.
  it("reads the filter choices and people again when the Library's titles change", () => {
    expect(EVENT_INVALIDATIONS.library_titles.prefixes).toContain("/v1/library/facets");
    expect(EVENT_INVALIDATIONS.library_titles.prefixes).toContain("/v1/library/people");
  });

  it("trusts nothing that moves with the clock, carries a signed URL, or has no frame", () => {
    for (const url of [
      "/v1/channels/now-next",
      "/v1/channels/9/timeline",
      "/v1/channels/9/upcoming",
      "/v1/channels/9/play-url",
      "/v1/guide",
      "/v1/proposals/7/outlook",
      "/v1/settings/secrets/token",
      "/v1/playout/sessions",
      "/v1/filler/readiness",
      "/v1/system/llm",
      "/v1/me",
    ]) {
      expect(isFrameFed([url]), url).toBe(false);
    }
    expect(isFrameFed([{ not: "a url" }])).toBe(false);
  });

  it("never lists a fed URL under a frame that does not invalidate it", () => {
    for (const type of EVENT_TYPES) {
      const row = EVENT_INVALIDATIONS[type];
      for (const pattern of row.fed ?? []) {
        expect(row.prefixes.length, `${type} feeds reads but invalidates none`).toBeGreaterThan(0);
        expect(pattern.source.startsWith("^")).toBe(true);
      }
    }
  });
});

describe("settings invalidation", () => {
  // The queries a saved setting can change. LLM status is one of them.
  const derived = [
    ["/v1/settings"],
    ["/v1/setup/status"],
    ["/v1/system/llm"],
    ["/v1/system/llm/discover"],
    ["/v1/filler/readiness"],
  ];

  it("maps the settings frame to every settings-derived query and nothing else", async () => {
    const qc = new QueryClient();
    for (const key of derived) await qc.prefetchQuery({ queryKey: key, queryFn: () => "x" });
    await qc.prefetchQuery({ queryKey: ["/v1/channels"], queryFn: () => "c" });

    invalidateForFrame(qc, "settings", {});

    for (const key of derived) expect(qc.getQueryState(key)?.isInvalidated, key[0]).toBe(true);
    expect(qc.getQueryState(["/v1/channels"])?.isInvalidated).toBe(false);
  });

  // The Guide's timezone is a setting, and the household read carries the same zone for every time
  // outside the Guide, so a saved setting must refetch it on a frame AND on the writer's own save.
  it.each([
    ["the settings frame", (qc: QueryClient) => invalidateForFrame(qc, "settings", {})],
    ["the writer's own save", (qc: QueryClient) => invalidateSettings(qc)],
  ])("refetches the household's zone on %s", async (_name, invalidate) => {
    const qc = new QueryClient();
    await qc.prefetchQuery({ queryKey: ["/v1/household"], queryFn: () => "h" });
    await qc.prefetchQuery({ queryKey: ["/v1/channels"], queryFn: () => "c" });

    await invalidate(qc);

    expect(qc.getQueryState(["/v1/household"])?.isInvalidated).toBe(true);
    expect(qc.getQueryState(["/v1/channels"])?.isInvalidated).toBe(false);
  });

  it("gives the save paths the same mapping through invalidateSettings", async () => {
    const qc = new QueryClient();
    await qc.prefetchQuery({ queryKey: ["/v1/system/llm"], queryFn: () => "x" });

    invalidateSettings(qc);

    expect(qc.getQueryState(["/v1/system/llm"])?.isInvalidated).toBe(true);
  });
});

describe("openEventStream", () => {
  it("uses an injected platform stream and ignores malformed latency frames", () => {
    const listeners = new Map<string, (event: EventStreamMessage) => void>();
    const close = vi.fn();
    const onChannel = vi.fn();
    const stop = openEventStream({ onChannel }, "http://loomarr.test/v1/events", (url) => {
      expect(url).toBe("http://loomarr.test/v1/events");
      return {
        addEventListener: (type, listener) => listeners.set(type, listener),
        close,
      };
    });

    listeners.get("channel")?.({ data: '{"channelId":"seven","status":"live"}' });
    listeners.get("channel")?.({ data: "not-json" });
    expect(onChannel).toHaveBeenCalledOnce();
    expect(onChannel).toHaveBeenCalledWith({ channelId: "seven", status: "live" });

    stop();
    expect(close).toHaveBeenCalledOnce();
  });

  it.each([
    ["not JSON", "not-json", 'Loomarr ignored a "channel" frame: it is not JSON'],
    ["missing a field", '{"status":"live"}', 'Loomarr ignored a "channel" frame: unexpected channelId'],
    [
      "of the wrong type",
      '{"channelId":7,"status":"live"}',
      'Loomarr ignored a "channel" frame: unexpected channelId',
    ],
    ["not an object", "null", 'Loomarr ignored a "channel" frame: unexpected (the payload)'],
  ])("drops and reports a frame that is %s", (_name, data, report) => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const listeners = new Map<string, (event: EventStreamMessage) => void>();
    const onChannel = vi.fn();
    openEventStream({ onChannel }, "http://loomarr.test/v1/events", () => ({
      addEventListener: (type, listener) => listeners.set(type, listener),
      close: () => {},
    }));

    expect(() => listeners.get("channel")?.({ data })).not.toThrow();

    expect(onChannel).not.toHaveBeenCalled();
    expect(warn).toHaveBeenCalledExactlyOnceWith(report);
    warn.mockRestore();
  });

  it("drops a database frame whose table rows are not the declared shape", () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const listeners = new Map<string, (event: EventStreamMessage) => void>();
    const onDatabase = vi.fn();
    openEventStream({ onDatabase }, "http://loomarr.test/v1/events", () => ({
      addEventListener: (type, listener) => listeners.set(type, listener),
      close: () => {},
    }));
    const frame = (tables: unknown) => ({
      data: JSON.stringify({ parity: "match", phase: "migrating", tables }),
    });

    listeners.get("database")?.(frame([{ table: "clips" }]));
    expect(onDatabase).not.toHaveBeenCalled();
    expect(warn).toHaveBeenCalledExactlyOnceWith('Loomarr ignored a "database" frame: unexpected tables');

    listeners.get("database")?.(frame([{ copied: 1, source: 2, table: "clips" }]));
    expect(onDatabase).toHaveBeenCalledOnce();
    warn.mockRestore();
  });

  // A newer server may add a field or an enum value; an older client keeps the frame.
  it("hands on extra fields and enum values it does not know", () => {
    const listeners = new Map<string, (event: EventStreamMessage) => void>();
    const onTitle = vi.fn();
    openEventStream({ onTitle }, "http://loomarr.test/v1/events", () => ({
      addEventListener: (type, listener) => listeners.set(type, listener),
      close: () => {},
    }));

    listeners.get("title")?.({ data: '{"key":"k","state":"paused","added":1}' });

    expect(onTitle).toHaveBeenCalledExactlyOnceWith({ key: "k", state: "paused", added: 1 });
  });

  it("lets a handler's own failure reach the stream, rather than reading it as a bad frame", () => {
    const listeners = new Map<string, (event: EventStreamMessage) => void>();
    openEventStream(
      {
        onChannel: () => {
          throw new Error("handler broke");
        },
      },
      "http://loomarr.test/v1/events",
      () => ({ addEventListener: (type, listener) => listeners.set(type, listener), close: () => {} }),
    );

    expect(() => listeners.get("channel")?.({ data: '{"channelId":"seven","status":"live"}' })).toThrow(
      "handler broke",
    );
  });
});

describe("a stream that opens", () => {
  // A route's loader reads before the layout opens the stream, so a change between that read and
  // the first open is a frame nobody heard: the first open re-reads too, not only a reconnect.
  it("tells of every open, the first included", () => {
    const listeners = new Map<string, (event: EventStreamMessage) => void>();
    const onOpen = vi.fn();
    const stop = openFrameStream(
      () => {},
      "http://loomarr.test/v1/events",
      () => ({ addEventListener: (type, listener) => listeners.set(type, listener), close: () => {} }),
      onOpen,
    );

    expect(onOpen).not.toHaveBeenCalled();
    listeners.get("open")?.({ data: "" });
    expect(onOpen).toHaveBeenCalledOnce();
    listeners.get("open")?.({ data: "" });
    expect(onOpen).toHaveBeenCalledTimes(2);
    stop();
  });

  it("refetches every read a frame feeds, whatever the frame would have said", async () => {
    const qc = new QueryClient();
    const fed = [
      ["/v1/library/status"],
      ["/v1/library/items", { limit: 60 }],
      ["/v1/channels"],
      ["/v1/jobs"],
    ];
    for (const key of fed) await qc.prefetchQuery({ queryKey: key, queryFn: () => "x" });
    await qc.prefetchQuery({ queryKey: ["/v1/auth/me"], queryFn: () => "me" });

    await invalidateMissedFrames(qc);

    // The library status is fed only by an idle scan frame; a reconnect refetches it regardless.
    for (const key of fed) expect(qc.getQueryState(key)?.isInvalidated, String(key[0])).toBe(true);
    expect(qc.getQueryState(["/v1/auth/me"])?.isInvalidated).toBe(false);
  });

  // An upgrade restarts the server, so its stream drops; coming back is the one cue that the
  // version may have changed.
  it("reads the server's version again, which only a restart changes", async () => {
    const qc = new QueryClient();
    await qc.prefetchQuery({ queryKey: ["/v1/system/version"], queryFn: () => "1.0.0" });

    await invalidateMissedFrames(qc);

    expect(qc.getQueryState(["/v1/system/version"])?.isInvalidated).toBe(true);
  });
});

describe("the browser stream", () => {
  class FakeSource {
    static readonly CLOSED = 2;
    static made: FakeSource[] = [];
    readyState = 1;
    private readonly listeners = new Map<string, ((event: unknown) => void)[]>();
    constructor(readonly url: string) {
      FakeSource.made.push(this);
    }
    addEventListener(type: string, listener: (event: unknown) => void) {
      this.listeners.set(type, [...(this.listeners.get(type) ?? []), listener]);
    }
    emit(type: string, event: unknown = {}) {
      for (const listener of this.listeners.get(type) ?? []) listener(event);
    }
    close() {
      this.readyState = FakeSource.CLOSED;
    }
  }

  beforeEach(() => {
    FakeSource.made = [];
    vi.useFakeTimers();
    vi.stubGlobal("EventSource", FakeSource);
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("opens a new source, with its listeners, in place of one a refused response closed", () => {
    const onChannel = vi.fn();
    const stream = browserEventStreamFactory("/v1/events");
    stream.addEventListener("channel", onChannel);

    // A dropped connection: the browser retries this one itself, so no second source is made.
    FakeSource.made[0]?.emit("error");
    vi.advanceTimersByTime(10_000);
    expect(FakeSource.made).toHaveLength(1);

    // A refused response: the source is closed for good.
    const first = FakeSource.made[0];
    if (first) first.readyState = FakeSource.CLOSED;
    first?.emit("error");
    vi.advanceTimersByTime(10_000);
    expect(FakeSource.made).toHaveLength(2);
    FakeSource.made[1]?.emit("channel", { data: "{}" });
    expect(onChannel).toHaveBeenCalledOnce();
    stream.close();
  });

  it("waits longer after each refusal in a row, and starts over once a source opens", () => {
    const stream = browserEventStreamFactory("/v1/events");
    const refuseLatest = () => {
      const latest = FakeSource.made.at(-1);
      if (latest) latest.readyState = FakeSource.CLOSED;
      latest?.emit("error");
    };
    // How long until the next source after a refusal, to the second.
    const nextWait = () => {
      const before = FakeSource.made.length;
      refuseLatest();
      let waited = 0;
      while (FakeSource.made.length === before && waited < 120) {
        vi.advanceTimersByTime(1000);
        waited += 1;
      }
      return waited;
    };

    expect([nextWait(), nextWait(), nextWait(), nextWait()]).toEqual([3, 6, 12, 24]);
    for (let refusal = 0; refusal < 4; refusal += 1) nextWait();
    expect(nextWait()).toBe(60);

    FakeSource.made.at(-1)?.emit("open");
    expect(nextWait()).toBe(3);
    stream.close();
  });

  it("opens no new source once it is closed", () => {
    const stream = browserEventStreamFactory("/v1/events");
    const first = FakeSource.made[0];
    if (first) first.readyState = FakeSource.CLOSED;
    first?.emit("error");
    stream.close();
    vi.advanceTimersByTime(10_000);
    expect(FakeSource.made).toHaveLength(1);
  });
});
