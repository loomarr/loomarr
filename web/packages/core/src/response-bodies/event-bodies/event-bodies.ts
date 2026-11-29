// The shape of each /v1/events frame. The generator emits no schema for server-sent events (its zod
// output for the route is `unknown`), so these are field tables written against the generated
// payload types: a field a table omits, or names with another type, does not compile. Only the
// fields listed are checked, and an enum is checked as a string, so a newer server's extra field or
// enum value does not cost an older client its frames.
//
// The event stream is part of the web app's first download, which has a size budget: this module
// imports no schema library and none of the generated schemas.

import type { DatabaseTable } from "@loomarr/api/models/databaseTable";

import type { EventPayloads, EventType } from "../../events/events.type";

type Kind<V> = V extends string
  ? "string"
  : V extends number
    ? "number"
    : V extends boolean
      ? "boolean"
      : V extends unknown[]
        ? "array"
        : never;

// Every field of T, each with the `typeof` it must have; a trailing `?` marks one the server may
// leave out (a `null` still fails). A payload the contract leaves open takes an empty table.
type Fields<T> = {
  [K in keyof T]-?: undefined extends T[K] ? `${Kind<NonNullable<T[K]>>}?` : Kind<NonNullable<T[K]>>;
};

const EVENT_BODIES: { [T in EventType]: Fields<EventPayloads[T]> } = {
  access: {},
  activity: {},
  channel: { channelId: "string", status: "string" },
  database: { error: "string?", parity: "string", phase: "string", tables: "array?" },
  diagnostic_events: {},
  diagnostic_processes: {},
  filler_clip: {
    detail: "string?",
    disposition: "string",
    hash: "string",
    name: "string?",
    progress: "number",
    reason: "string?",
    stage: "string",
    status: "string",
  },
  filler_ingest: {
    empty: "number",
    error: "string?",
    failed: "number",
    fetched: "number",
    jobId: "string",
    skipped: "number",
    status: "string",
  },
  filler_split: {
    clipHash: "string",
    error: "string?",
    jobId: "string",
    proposalId: "string?",
    segments: "number",
    status: "string",
  },
  health: {},
  job: { name: "string" },
  library_folder: { folders: "number", path: "string", state: "string", videos: "number" },
  library_roots: {},
  library_scan: {
    current: "string?",
    done: "number",
    etaSeconds: "number?",
    paused: "boolean",
    quiet: "boolean",
    step: "string",
    stepNumber: "number",
    total: "number",
  },
  library_titles: {},
  llm_pull: {
    completed: "number",
    error: "string?",
    jobId: "string",
    model: "string",
    percent: "number",
    status: "string",
    total: "number",
  },
  playout: { active: "number" },
  proposal: {},
  settings: {},
  suggestion: { jobId: "string", phase: "string", round: "number" },
  title: { key: "string", name: "string?", state: "string" },
  viewing: {},
};

const DATABASE_TABLE: Fields<DatabaseTable> = { copied: "number", source: "number", table: "string" };

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === "object" && value !== null && !Array.isArray(value);

const badFields = (value: Record<string, unknown>, fields: object): string[] =>
  (Object.entries(fields) as [string, string][])
    .filter(([name, expected]) => {
      const field = value[name];
      const optional = expected.endsWith("?");
      if (optional && field === undefined) return false;
      const kind = optional ? expected.slice(0, -1) : expected;
      return kind === "array" ? !Array.isArray(field) : typeof field !== kind;
    })
    .map(([name]) => name);

/** What is wrong with a frame's payload, by field name; empty when it is the shape its type declares. */
const frameProblems = (type: EventType, body: unknown): string[] => {
  if (!isObject(body)) return ["(the payload)"];
  const bad = badFields(body, EVENT_BODIES[type]);
  const tables = type === "database" ? body.tables : undefined;
  if (Array.isArray(tables) && !tables.every((t) => isObject(t) && !badFields(t, DATABASE_TABLE).length))
    bad.push("tables");
  return bad;
};

export { frameProblems };
