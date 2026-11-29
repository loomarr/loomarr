// Package playout is Loomarr's own streaming engine (design §9.1): it turns a channel's
// computed lineup into a continuous MPEG-TS a media server can tune, without Tunarr.
//
// # The mechanism
//
// The hard part of live TV is not encoding, it is CONTINUITY: one unbroken byte stream whose
// content changes at programme boundaries. Splicing encoders together is the obvious approach
// and it is a tar pit — timestamps, keyframes, and stream parameters all have to be reconciled
// across the join.
//
// Nothing here splices transport files. This package builds each encode; the channel packager and
// the origin that serves it (package hls, #1512) run them. The packager asks the
// application what is on (PackagerSource.ItemAt), runs one encoder per scheduled item into its
// slot of frames, and stitches the fragments in-process onto one monotonic timeline: every item
// encodes to the same output parameters, so a boundary is a keyframe, not a decoder reset. The
// slot end is an explicit block boundary: the packager resolves the next authoritative
// timeline.Airing from the wall clock.
//
//	packager (channel, format) ──> item encoder ──> programme fragments ─┐
//	                           └─> item encoder ──> commercial / card ───┴─> fMP4 HLS, MPEG-TS
//
// # The invariants
//
// These are the properties the rest of the system relies on. Each one has a test, and each one
// has broken a live channel at least once when it did not.
//
//   - ONE SOURCE OF TRUTH FOR "WHAT IS ON". Reconciliation persists the accepted Desired cycle;
//     timeline.AiringAt and the current timeline.BroadcastsBetween segment walk the same cycle
//     arithmetic over that snapshot. CyclePreview forecasts future windows and unsaved edits, but is never called by the
//     encoder at a programme boundary: its mutable airing-history inputs could otherwise reorder
//     the deck while it is playing.
//
//   - A CHANNEL IS A WALL CLOCK, NOT A PLAYLIST. Tuning in 40 minutes into a 60-minute film
//     lands 40 minutes in, for every viewer simultaneously. That is what `epoch` anchors: a
//     persisted first-live origin that survives restarts and reconciles. It is stamped once,
//     rather than recomputed from query time, process start, or Channel.UpdatedAt.
//
//   - NOMINAL TIME IS NEVER AIRTIME. A pending acquisition has no known duration. Giving it one
//     inside the cycle arithmetic would grow the cycle, shift every later programme, and make
//     the encoder air silence for an invented length. Display width for such a slot is a
//     PROJECTION concern (timeline.BroadcastsWithPending), never part of the cycle arithmetic
//     in internal/playout/timeline.
//
// # What lives here, and what deliberately does not
//
// This package is the MECHANISM: encoder capability probing, argument construction, the quality
// ladder, and session/viewer bookkeeping. The cycle arithmetic and XMLTV rendering are
// internal/playout/timeline, pure functions over the schedule. Neither knows anything about
// stores, media servers, settings, or HTTP handlers.
//
// The WIRING lives in internal/playout/resolve, internal/playout/guide and internal/api. That split is why this
// package can be tested without a database or a network, and it is worth preserving: the moment
// playout can reach a store, "what is on now" grows a second answer.
//
// # Encoding
//
// DetectObserved TRIAL-ENCODES each candidate rather than trusting `ffmpeg -encoders`, which happily
// lists encoders the hardware cannot run — the trap that took a live channel down when a host
// advertised h264_vulkan and the container had no /dev/dri. Nine encoder families are supported
// with per-family argument vocabularies; software is always the floor, never a failure.
//
// See PROGRESS.md ("Playout: five traps that each cost a live channel") for the hardware-encode
// findings — four of them had green tests over them the whole time.
package playout
