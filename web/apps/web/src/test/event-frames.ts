// One complete frame of every type, as the server sends them: the stream drops a partial one.
import type { EventPayloads } from "@loomarr/core/events";

const eventFrames: EventPayloads = {
  access: {},
  activity: {},
  channel: { channelId: "c1", status: "live" },
  database: { parity: "unknown", phase: "idle" },
  diagnostic_events: {},
  diagnostic_processes: {},
  filler_clip: { disposition: "running", hash: "h1", progress: 0, stage: "probe", status: "running" },
  filler_ingest: { empty: 0, failed: 0, fetched: 0, jobId: "j", skipped: 0, status: "starting" },
  filler_split: { clipHash: "h1", jobId: "j", segments: 0, status: "running" },
  health: {},
  job: { name: "scan" },
  library_folder: { folders: 0, path: "/media", state: "counted", videos: 0 },
  library_roots: {},
  library_scan: {
    done: 0,
    paused: false,
    quiet: false,
    step: "walking",
    stepNumber: 1,
    total: 0,
  },
  library_titles: {},
  llm_pull: { completed: 0, jobId: "j", model: "m", percent: 0, status: "pulling manifest", total: 0 },
  playout: { active: 0 },
  proposal: {},
  settings: {},
  suggestion: { jobId: "j", phase: "searching", round: 0 },
  title: { key: "k", state: "wanted" },
  viewing: {},
};

export { eventFrames };
