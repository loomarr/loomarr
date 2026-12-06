// Package progress owns a library import's progress: the three steps it shows the maintainer
// (walking, reading, looking up), each step's done and total counts, its rate and ETA, and whether
// the pass was asked for. A Tracker is safe for concurrent use and tells one listener of every
// change; a Snapshot is the frame the API and the event stream show.
package progress
