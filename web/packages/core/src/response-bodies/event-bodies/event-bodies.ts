// The shape of each /v1/events frame. The generator emits no schema for server-sent events (its zod
// output for the route is `unknown`), so these are written by hand against the generated payload
// types: a field the contract requires and this omits, or types differently, does not compile.
// Fields beyond the schema pass through as sent, and enums accept any string, so a newer server
// does not cost an older client its frames.
//
// The event stream is part of the web app's first download, which has a size budget: this module
// uses `zod/mini` and stays free of the generated schemas.

import type { DatabaseTable } from "@loomarr/api/models/databaseTable";
import * as z from "zod/mini";

import type { EventPayloads, EventType } from "../../events/events.type";

const text = z.string();
const count = z.number();
const flag = z.boolean();
const optionalText = z.optional(text);

// A field the contract lists as an enum: any string, keeping the listed type.
const openEnum = <T extends string>() => z.custom<T>((value) => typeof value === "string");

// A frame that carries nothing the client reads: any object.
const anyObject = z.record(z.string(), z.unknown());

const table: z.ZodMiniType<DatabaseTable> = z.looseObject({ copied: count, source: count, table: text });

const EVENT_BODIES: { [T in EventType]: z.ZodMiniType<EventPayloads[T]> } = {
  access: anyObject,
  activity: anyObject,
  channel: z.looseObject({ channelId: text, status: text }),
  database: z.looseObject({
    error: optionalText,
    parity: openEnum<EventPayloads["database"]["parity"]>(),
    phase: openEnum<EventPayloads["database"]["phase"]>(),
    tables: z.optional(z.array(table)),
  }),
  diagnostic_events: anyObject,
  diagnostic_processes: anyObject,
  filler_clip: z.looseObject({
    detail: optionalText,
    disposition: openEnum<EventPayloads["filler_clip"]["disposition"]>(),
    hash: text,
    name: optionalText,
    progress: count,
    reason: optionalText,
    stage: openEnum<EventPayloads["filler_clip"]["stage"]>(),
    status: openEnum<EventPayloads["filler_clip"]["status"]>(),
  }),
  filler_ingest: z.looseObject({
    empty: count,
    error: optionalText,
    failed: count,
    fetched: count,
    jobId: text,
    skipped: count,
    status: openEnum<EventPayloads["filler_ingest"]["status"]>(),
  }),
  filler_split: z.looseObject({
    clipHash: text,
    error: optionalText,
    jobId: text,
    proposalId: optionalText,
    segments: count,
    status: openEnum<EventPayloads["filler_split"]["status"]>(),
  }),
  health: anyObject,
  job: z.looseObject({ name: text }),
  library_folder: z.looseObject({
    folders: count,
    path: text,
    state: openEnum<EventPayloads["library_folder"]["state"]>(),
    videos: count,
  }),
  library_roots: anyObject,
  library_scan: z.looseObject({
    current: optionalText,
    done: count,
    etaSeconds: z.optional(count),
    paused: flag,
    quiet: flag,
    step: openEnum<EventPayloads["library_scan"]["step"]>(),
    stepNumber: count,
    total: count,
  }),
  library_titles: anyObject,
  llm_pull: z.looseObject({
    completed: count,
    error: optionalText,
    jobId: text,
    model: text,
    percent: count,
    status: text,
    total: count,
  }),
  playout: z.looseObject({ active: count }),
  proposal: anyObject,
  settings: anyObject,
  suggestion: z.looseObject({
    jobId: text,
    phase: openEnum<EventPayloads["suggestion"]["phase"]>(),
    round: count,
  }),
  title: z.looseObject({
    key: text,
    name: optionalText,
    state: openEnum<EventPayloads["title"]["state"]>(),
  }),
  viewing: anyObject,
};

export { EVENT_BODIES };
