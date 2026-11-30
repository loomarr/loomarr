package records

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

func testClipFilters(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	c1 := sampleClip("c1", "Crunchlings", clips.Commercial, 1992, clips.Kids, "cereal")
	c1.GeographicScope, c1.Country = pod.GeographicLocal, "US"
	c1.Network, c1.Station, c1.AirDate, c1.GeoEvidence = "Kestrel One", "fcc:900001", "1992-04-03", "filename: WKTL 1992-04-03"
	putClip(t, s, c1)
	putClip(t, s, sampleClip("c2", "Shell Squad figures", clips.Commercial, 1994, clips.Kids, "toys"))
	putClip(t, s, sampleClip("b1", "Bumper", clips.Bumper, 1992, clips.General, ""))
	putClip(t, s, sampleClip("u1", "untagged.mp4", clips.Commercial, 0, "", "")) // untagged

	// Round-trip.
	got, err := s.GetClip(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Crunchlings" || got.Role != clips.Commercial || got.Era != 1992 || got.Audience != clips.Kids || got.Category != "cereal" {
		t.Errorf("clip round-trip mismatch: %+v", got.Clip)
	}
	if got.DurationMs != 30000 {
		t.Errorf("duration lost: %d", got.DurationMs)
	}
	if got.GeographicScope != pod.GeographicLocal || got.Country != "US" ||
		got.Network != "Kestrel One" || got.Station != "fcc:900001" || got.AirDate != "1992-04-03" || got.GeoEvidence == "" {
		t.Errorf("geography round-trip mismatch: %+v", got.Clip)
	}
	if _, err := s.GetClip(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetClip(missing) = %v, want ErrNotFound", err)
	}

	// Filter by kind.
	comms, _ := s.ListClips(ctx, ClipFilter{Role: clips.Commercial})
	if len(comms) != 3 {
		t.Errorf("kind=commercial = %d, want 3", len(comms))
	}
	// Filter by audience + era.
	// ⚠ Assert on Hash, not Path: identity is the hash (§10 V38c). Asserting the path here read
	// as correct only while the fixture made the two equal.
	kids92, _ := s.ListClips(ctx, ClipFilter{Audience: clips.Kids, Era: 1992})
	if len(kids92) != 1 || kids92[0].Hash != "c1" {
		t.Errorf("kids+1992 = %+v, want just c1", ids2(kids92))
	}
	local, _ := s.ListClips(ctx, ClipFilter{GeographicScope: pod.GeographicLocal, Country: "us"})
	if len(local) != 1 || local[0].Hash != "c1" {
		t.Errorf("US local geography = %+v, want just c1", ids2(local))
	}
	setClipGeography(t, s, "c1", clipstore.ClipGeography{Scope: "national", Country: "CA", Network: "Loon Network"}, "operator", time.Now())
	updated, _ := s.GetClip(ctx, "c1")
	if updated.GeographicScope != pod.GeographicNational || updated.Country != "CA" || updated.GeoEvidence != "operator" {
		t.Errorf("updated geography = %+v", updated.Clip)
	}
	// Untagged only.
	untagged, _ := s.ListClips(ctx, ClipFilter{UntaggedOnly: true})
	if len(untagged) != 1 || untagged[0].Hash != "u1" {
		t.Errorf("untagged = %+v, want just u1", ids2(untagged))
	}
	// Empty filter = all.
	all, _ := s.ListClips(ctx, ClipFilter{})
	if len(all) != 4 {
		t.Errorf("no filter = %d, want 4", len(all))
	}
}

// testClipNeedsDetailsAgreesWithSQL pins the store's UntaggedOnly SQL to clipcatalog's Go
// NeedsDetails predicate, which feeds ClipDTO.needsDetails. If they drift, the Library's
// "Needs details" chip and its "Untagged only" filter disagree about the same clip.
//
// The verdict is taken from the STORED rows, so a column that does not round-trip cannot make the
// Go side agree by accident.
func testClipNeedsDetailsAgreesWithSQL(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	fixtures := []Clip{
		sampleClip("full", "full.mp4", clips.Commercial, 1991, clips.Kids, "toys"),
		sampleClip("no-era", "no-era.mp4", clips.Commercial, 0, clips.Kids, "toys"),
		sampleClip("no-aud", "no-aud.mp4", clips.Commercial, 1991, "", "toys"),
		sampleClip("no-cat", "no-cat.mp4", clips.Commercial, 1991, clips.Kids, ""),
		sampleClip("bare", "bare.mp4", clips.Commercial, 0, "", ""),
		sampleClip("bumper", "bumper.mp4", clips.Bumper, 0, "", ""),
		sampleClip("station", "station.mp4", clips.StationID, 0, "", ""),
		sampleClip("psa", "psa.mp4", clips.PSA, 1991, "", ""),
	}
	for _, c := range fixtures {
		putClip(t, s, c)
	}
	stored, err := s.ListClips(ctx, ClipFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != len(fixtures) {
		t.Fatalf("stored %d clips, want %d", len(stored), len(fixtures))
	}
	want := map[string]bool{}
	for _, c := range stored {
		if c.NeedsDetails() {
			want[c.Hash] = true
		}
	}
	// Not vacuous: four commercials miss a tag, and no non-commercial ever needs details.
	if len(want) != 4 || want["full"] || want["bumper"] || want["station"] || want["psa"] {
		t.Fatalf("Go NeedsDetails = %v, want exactly no-era, no-aud, no-cat, bare", want)
	}
	untagged, err := s.ListClips(ctx, ClipFilter{UntaggedOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range untagged {
		got[c.Hash] = true
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("UntaggedOnly SQL selected %v, Go NeedsDetails selected %v — the predicates have drifted", got, want)
	}
}

func testClipTagsAndPrune(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	_ = s.UpsertClip(ctx, sampleClip("u1", "untagged.mp4", clips.Commercial, 0, "", ""))
	_ = s.UpsertClip(ctx, sampleClip("keep", "keep.mp4", clips.Bumper, 1992, clips.General, ""))

	// Tag the untagged clip (the AI-tagging job path).
	if err := s.SetClipTags(ctx, "u1", []string{"cereal"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateClipClassification(ctx, "u1", 1994, "kids", now); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetClip(ctx, "u1")
	if got.Era != 1994 || got.Audience != clips.Kids || got.Category != "cereal" {
		t.Errorf("tag update didn't persist: %+v", got.Clip)
	}
	if !got.Tagged() {
		t.Error("clip should be Tagged() after update")
	}
	// Tagging a missing clip → ErrNotFound.
	if err := s.UpdateClipClassification(ctx, "gone", 1990, "kids", now); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateClipClassification(missing) = %v, want ErrNotFound", err)
	}

	// Prune: keep only "keep" — u1 is removed (it left the media server's library).
	n, err := s.DeleteClipsNotIn(ctx, []string{"keep"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("prune removed %d, want 1", n)
	}
	if _, err := s.GetClip(ctx, "u1"); !errors.Is(err, ErrNotFound) {
		t.Error("pruned clip still present")
	}
	if _, err := s.GetClip(ctx, "keep"); err != nil {
		t.Error("kept clip was wrongly pruned")
	}
	// Prune with empty keep set deletes all.
	n, _ = s.DeleteClipsNotIn(ctx, nil)
	if n != 1 {
		t.Errorf("prune-all removed %d, want 1", n)
	}
}

// testClipNameSearch covers the §7.2 `name LIKE` clip search. It is in the shared suite
// because the two dialects disagree by default: SQLite's LIKE folds ASCII case while
// Postgres's does not, so a naive implementation would make search case-sensitive on
// exactly one backend — the dialect fork the store rules forbid.
func testClipNameSearch(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	putClip(t, s, sampleClip("c1", "Brightfield Crunchlings", clips.Commercial, 1992, clips.Kids, "cereal"))
	putClip(t, s, sampleClip("c2", "Shell Squad figures", clips.Commercial, 1994, clips.Kids, "toys"))
	putClip(t, s, sampleClip("c3", "100% Juice", clips.Commercial, 1993, clips.Kids, "drinks"))

	names := func(f ClipFilter) []string {
		t.Helper()
		got, err := s.ListClips(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(got))
		for _, c := range got {
			out = append(out, c.Name)
		}
		return out
	}

	// Substring, and case-insensitive on BOTH backends.
	if got := names(ClipFilter{Query: "crunchlings"}); len(got) != 1 || got[0] != "Brightfield Crunchlings" {
		t.Errorf("Query=crunchlings → %v, want [Brightfield Crunchlings] (case-insensitive on both dialects)", got)
	}
	if got := names(ClipFilter{Query: "BRIGHTFIELD"}); len(got) != 1 {
		t.Errorf("Query=BRIGHTFIELD → %v, want 1 match", got)
	}

	// A literal % must not act as a wildcard. Without escaping this returns everything,
	// which reads as "search is broken" and scans the whole table.
	if got := names(ClipFilter{Query: "%"}); len(got) != 1 || got[0] != "100% Juice" {
		t.Errorf("Query=%% → %v, want only [100%% Juice] — %% must be literal, not a wildcard", got)
	}
	// Likewise _, which would otherwise match any single character.
	if got := names(ClipFilter{Query: "_"}); len(got) != 0 {
		t.Errorf("Query=_ → %v, want none — _ must be literal, not a single-char wildcard", got)
	}

	// Search composes with the other filters rather than replacing them.
	if got := names(ClipFilter{Query: "e", Category: "toys"}); len(got) != 1 || got[0] != "Shell Squad figures" {
		t.Errorf("Query+Category → %v, want [Shell Squad figures]", got)
	}
}

// V28: play counters are written ONLY by RecordClipPlay, and a re-sync must not reset them.
//
// The reset is the bug worth pinning: UpsertClip lists most columns in its ON CONFLICT DO
// UPDATE, so adding play_count there would zero every counter on each sync pass — silently,
// and visible only as "usage never goes up".
func testClipPlayCounters(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	mustSaveChannel(t, s, sampleChannel("channel-1", 1, time.Time{}))

	c := sampleClip("1994/toys.mp4", "Shell Squad toys", clips.Commercial, 1994, clips.Kids, "toys")
	c.Thumbnail = "1994/toys.jpg"
	// ⚠ The animated preview is a SEPARATE column, not derived from the still (V39, 00035). Both
	// are asserted here because a column added to the INSERT and forgotten in the SELECT (or
	// vice versa) is a silent data loss the type system cannot see — the two lists are
	// hand-maintained and positional.
	c.Preview = "1994/toys.webp"
	// The detected language (V40, 00036) — a third hand-maintained position in the same lists.
	c.Language = "en"
	if err := s.UpsertClip(ctx, c); err != nil {
		t.Fatalf("seed clip: %v", err)
	}

	// ⚠ Read by HASH, not path. `GetClip`, `RecordClipPlay` and `UpdateClipClassification` are all keyed
	// `WHERE hash = ?`; passing a path returns ErrNotFound. This test used `c.Path` throughout
	// while the fixture made the two equal, so it could not distinguish the two keys — and the
	// production callers that passed a path went undetected for two releases (see `clipAt`).
	got, err := s.GetClip(ctx, c.Hash)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Thumbnail != "1994/toys.jpg" {
		t.Errorf("thumbnail = %q, want it round-tripped", got.Thumbnail)
	}
	if got.Preview != "1994/toys.webp" {
		t.Errorf("preview = %q, want it round-tripped — a preview that vanishes on read means "+
			"every card silently falls back to its still", got.Preview)
	}
	// ⚠ A language that vanishes on read reads as NOT YET CHECKED, so the detection job would
	// re-run forever — and on the local backend that is ~341s of QEMU per clip, every cycle.
	if got.Language != "en" {
		t.Errorf("language = %q, want it round-tripped", got.Language)
	}
	if got.PlayCount != 0 || !got.LastPlayedAt.IsZero() {
		t.Errorf("a fresh clip must start unplayed, got count=%d at=%v", got.PlayCount, got.LastPlayedAt)
	}

	aired := time.Unix(1_800_000_000, 0).UTC()
	for i := 0; i < 3; i++ {
		at := aired.Add(time.Duration(i) * time.Minute)
		if _, err := s.RecordClipPlay(ctx, "channel-1", c.Hash, at, at); err != nil {
			t.Fatalf("record play %d: %v", i, err)
		}
	}
	lastAired := aired.Add(2 * time.Minute)
	got, _ = s.GetClip(ctx, c.Hash)
	if got.PlayCount != 3 {
		t.Errorf("play count = %d, want 3", got.PlayCount)
	}
	if !got.LastPlayedAt.Equal(lastAired) {
		t.Errorf("last played = %v, want %v", got.LastPlayedAt, lastAired)
	}

	// A re-sync (what the periodic scan does) must leave the counters alone. Everything else
	// about the row is legitimately refreshed.
	c.Name = "Shell Squad toys (renamed)"
	if err := s.UpsertClip(ctx, c); err != nil {
		t.Fatalf("re-sync: %v", err)
	}
	got, _ = s.GetClip(ctx, c.Hash)
	if got.Name != "Shell Squad toys (renamed)" {
		t.Errorf("a re-sync must refresh the name, got %q", got.Name)
	}
	if got.PlayCount != 3 {
		t.Errorf("a re-sync RESET the play count to %d — play_count must not be in the DO UPDATE list", got.PlayCount)
	}
	if !got.LastPlayedAt.Equal(lastAired) {
		t.Errorf("a re-sync reset last_played_at to %v", got.LastPlayedAt)
	}

	// Playout may resolve a clip the catalog has since pruned; that is telemetry missing a
	// row, not a playback error.
	if _, err := s.RecordClipPlay(ctx, "channel-1", "gone/missing.mp4", aired, aired); err != nil {
		t.Errorf("recording a play for a pruned clip must not error, got %v", err)
	}
}

// V58, #2017: rotation history is the household's, durable when a catalog row or a channel
// disappears, bounded per clip, and cut at a break's start and settle so an airing recorded while
// the break airs cannot reshuffle its tail.
func testClipExposureRotation(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	mustSaveChannel(t, s, sampleChannel("channel-a", 1, time.Time{}))
	mustSaveChannel(t, s, sampleChannel("channel-b", 2, time.Time{}))
	clip := sampleClip("rotation-hash", "rotation.mp4", clips.Commercial, 1994, clips.Kids, "toys")
	if err := s.UpsertClip(ctx, clip); err != nil {
		t.Fatal(err)
	}
	first := time.UnixMilli(1_800_000_000_123).UTC()
	second := first.Add(2 * time.Second)
	ahead := func(at time.Time) time.Time { return at.Add(-12 * time.Second) } // playout's run-ahead
	if recorded, err := s.RecordClipPlay(ctx, "channel-a", clip.Hash, first, ahead(first)); err != nil {
		t.Fatal(err)
	} else if !recorded {
		t.Fatal("first scheduled start was not reported as a new airing")
	}
	// A resolver can ask about the active clip more than once. The scheduled start is stable,
	// so a repeated write for that start is one airing, not another viewer or another play.
	if recorded, err := s.RecordClipPlay(ctx, "channel-a", clip.Hash, first, first); err != nil {
		t.Fatal(err)
	} else if recorded {
		t.Fatal("duplicate scheduled start was reported as another airing")
	}
	if recorded, err := s.RecordClipPlay(ctx, "channel-b", clip.Hash, second, ahead(second)); err != nil {
		t.Fatal(err)
	} else if !recorded {
		t.Fatal("same clip on another channel was not reported as an independent airing")
	}
	if recorded, err := s.RecordClipPlay(ctx, "channel-a", clip.Hash, second, ahead(second)); err != nil {
		t.Fatal(err)
	} else if !recorded {
		t.Fatal("later scheduled start was not reported as a new airing")
	}

	all, err := exposuresBefore(ctx, s, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := all[clip.Hash]; got.PlayCount != 3 || !got.LastPlayedAt.Equal(second) {
		t.Fatalf("household exposure = %+v, want both channels' three airings, latest at %v", got, second)
	}
	// Supply sizes each era's pool from the channels its evenings were watched on (#2035).
	airings, err := s.FillerAirings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	onChannel := map[string]int{}
	for _, a := range airings {
		onChannel[a.ChannelID]++
	}
	if onChannel["channel-a"] != 2 || onChannel["channel-b"] != 1 {
		t.Fatalf("airings by channel = %v, want two on channel-a and one on channel-b", onChannel)
	}
	storedClip, err := s.GetClip(ctx, clip.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if storedClip.PlayCount != 3 {
		t.Fatalf("global clip count = %d, want the three distinct channel/start airings", storedClip.PlayCount)
	}

	beforeBreak, err := exposuresBefore(ctx, s, second, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := beforeBreak[clip.Hash]; got.PlayCount != 1 || !got.LastPlayedAt.Equal(first) {
		t.Fatalf("break snapshot = %+v, want the history immediately before its cutoff", got)
	}
	// A tune-in on channel-b records, as the break airs, a clip that started before the break.
	tuneIn := sampleClip("tune-in-hash", "tune-in.mp4", clips.Commercial, 1994, clips.Kids, "toys")
	if _, err := s.RecordClipPlay(ctx, "channel-b", tuneIn.Hash, first.Add(-time.Minute), second.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	onAir, err := exposuresBefore(ctx, s, second, 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := onAir[tuneIn.Hash]; ok {
		t.Fatalf("break snapshot = %+v counts an airing recorded after the break began", onAir)
	}

	// Duplicate callbacks for one scheduled start are idempotent, including when two replicas
	// race. This pins the upsert arithmetic on both SQLite and Postgres rather than relying on
	// process-local memory.
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.RecordClipPlay(ctx, "channel-a", clip.Hash, second, second)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent record: %v", err)
		}
	}
	all, err = exposuresBefore(ctx, s, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := all[clip.Hash]; got.PlayCount != 3 || !got.LastPlayedAt.Equal(second) {
		t.Fatalf("concurrent exposure = %+v, want three distinct channel/start airings", got)
	}

	// Every airing inside the history age is kept, however many channels aired the clip: a break on
	// air may count any of them, and supply sizes the pool from them.
	for i := 1; i <= 5; i++ {
		at := second.Add(time.Duration(i) * time.Hour)
		if _, err := s.RecordClipPlay(ctx, "channel-b", clip.Hash, at, ahead(at)); err != nil {
			t.Fatal(err)
		}
	}
	all, err = exposuresBefore(ctx, s, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := all[clip.Hash]; got.PlayCount != 8 {
		t.Fatalf("exposure within the history age = %+v, want all eight airings kept", got)
	}
	// Past the history age, only a clip's newest four are kept, so the history stays bounded.
	day := clips.AiringHistoryAge + time.Hour
	for i := 1; i <= 5; i++ {
		at := second.Add(time.Duration(i) * day)
		if _, err := s.RecordClipPlay(ctx, "channel-b", clip.Hash, at, ahead(at)); err != nil {
			t.Fatal(err)
		}
	}
	latest := second.Add(5 * day)
	all, err = exposuresBefore(ctx, s, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := all[clip.Hash]; got.PlayCount != 4 || !got.LastPlayedAt.Equal(latest) {
		t.Fatalf("trimmed exposure = %+v, want the newest four airings, latest at %v", got, latest)
	}
	// A break between the kept airings still sees the latest one before it.
	mid, err := exposuresBefore(ctx, s, second.Add(3*day+time.Minute), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := mid[clip.Hash]; got.PlayCount != 2 || !got.LastPlayedAt.Equal(second.Add(3*day)) {
		t.Fatalf("snapshot inside the kept airings = %+v, want the two before it", got)
	}
	// An airing older than all of those, written late, is not trimmed by its own write: resolving
	// it again is still one airing.
	for i, want := range []bool{true, false} {
		recorded, err := s.RecordClipPlay(ctx, "channel-c", clip.Hash, first, latest)
		if err != nil {
			t.Fatal(err)
		}
		if recorded != want {
			t.Fatalf("late write %d of one old airing reported recorded=%v, want %v", i+1, recorded, want)
		}
	}

	// A missing catalog row still records actual airing truth. Re-admission must retain it.
	missing := "removed-and-reready"
	if _, err := s.RecordClipPlay(ctx, "channel-a", missing, second, ahead(second)); err != nil {
		t.Fatal(err)
	}
	all, err = exposuresBefore(ctx, s, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := all[missing]; got.PlayCount != 1 || !got.LastPlayedAt.Equal(second) {
		t.Fatalf("pruned clip exposure = %+v, want durable actual airing", got)
	}
	restored := sampleClip(missing, "restored.mp4", clips.Commercial, 1994, clips.Kids, "toys")
	if err := s.UpsertClip(ctx, restored); err != nil {
		t.Fatal(err)
	}
	all, err = exposuresBefore(ctx, s, time.Time{}, 0)
	if err != nil || all[missing].PlayCount != 1 {
		t.Fatalf("re-admission lost exposure: %+v (err=%v)", all[missing], err)
	}
	// What the household saw on a channel it deleted, it still saw.
	channel, err := s.GetChannel(ctx, "channel-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteChannel(ctx, channel.ID, channel.Revision); err != nil {
		t.Fatal(err)
	}
	all, err = exposuresBefore(ctx, s, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if all[missing].PlayCount != 1 {
		t.Fatalf("deleting a channel dropped the household's airings: %+v", all)
	}
}

// testClipKeyIsHashNotPath pins WHICH key the clip writers take (§10 V38c).
//
// ⚠ This test exists because the absence of it cost two releases. `Hash` (identity) and `Path`
// (location) are both strings, so passing the wrong one is invisible to the compiler — and every
// fixture in this suite set them to the same value, so it was invisible to the tests too. Two
// production callers passed a path into a hash-keyed UPDATE: the AI tagger aborted on its first
// clip (ErrNotFound is fatal there) and play counters silently never moved.
//
// The assertions are deliberately negative — "a path must NOT work" — because the positive case
// passes just as happily against a store that accepts either.
func testClipKeyIsHashNotPath(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	mustSaveChannel(t, s, sampleChannel("channel-1", 1, time.Time{}))

	c := sampleClip("k1", "keyed.mp4", clips.Commercial, 0, "", "")
	if c.Hash == c.Path {
		t.Fatalf("fixture bug: hash and path are equal (%q) — this test cannot distinguish the "+
			"two keys and neither can any other test in this file", c.Hash)
	}
	if err := s.UpsertClip(ctx, c); err != nil {
		t.Fatal(err)
	}

	// GetClip is hash-keyed.
	if _, err := s.GetClip(ctx, c.Path); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetClip(path) = %v, want ErrNotFound — GetClip is keyed WHERE hash = ?", err)
	}
	if _, err := s.GetClip(ctx, c.Hash); err != nil {
		t.Errorf("GetClip(hash) = %v, want it to resolve", err)
	}

	// UpdateClipClassification is hash-keyed, and its ErrNotFound is fatal to the tagging job.
	if err := s.UpdateClipClassification(ctx, c.Path, 1994, "kids", now); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateClipClassification(path) = %v, want ErrNotFound — the tagger must pass the hash", err)
	}
	if err := s.UpdateClipClassification(ctx, c.Hash, 1994, "kids", now); err != nil {
		t.Errorf("UpdateClipClassification(hash) = %v, want it to apply", err)
	}

	// RecordClipPlay is hash-keyed and deliberately silent on a miss, so assert the COUNTER
	// rather than the error — a path that no-ops returns nil either way.
	if _, err := s.RecordClipPlay(ctx, "channel-1", c.Path, now, now); err != nil {
		t.Errorf("RecordClipPlay(path) = %v, want a silent no-op", err)
	}
	got, _ := s.GetClip(ctx, c.Hash)
	if got.PlayCount != 0 {
		t.Errorf("play count = %d after recording against a PATH, want 0", got.PlayCount)
	}
	if _, err := s.RecordClipPlay(ctx, "channel-1", c.Hash, now, now); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetClip(ctx, c.Hash)
	if got.PlayCount != 1 {
		t.Errorf("play count = %d after recording against the HASH, want 1", got.PlayCount)
	}

	// SetClipLanguage is the other half of the split: path-keyed, by design (the language job
	// walks the filesystem). Pinned so a well-meaning "consistency" change has to be deliberate.
	if err := s.SetClipLanguage(ctx, c.Path, "en", now); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetClip(ctx, c.Hash)
	if got.Language != "en" {
		t.Errorf("language = %q, want %q — SetClipLanguage is keyed WHERE path = ?", got.Language, "en")
	}

	// SetClipTranscript joins the path-keyed job writers (§10 V44). Same split, same reason.
	if err := s.SetClipTranscript(ctx, c.Path, "buy our cereal today", now); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetClip(ctx, c.Hash)
	if got.Transcript != "buy our cereal today" {
		t.Errorf("transcript = %q, want the recorded text — SetClipTranscript is keyed WHERE path = ?", got.Transcript)
	}

	// SetClipBrand is the TEXT tagger's grounded brand writer (§10 V44) — path-keyed like the
	// transcript writer, and it writes `brand` and nothing else.
	if err := s.SetClipBrand(ctx, c.Path, "Post", now); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetClip(ctx, c.Hash)
	if got.Brand != "Post" {
		t.Errorf("brand = %q, want %q — SetClipBrand is keyed WHERE path = ?", got.Brand, "Post")
	}
	if got.VisibleText != "" {
		t.Errorf("visible text = %q after a TEXT brand write — SetClipBrand must not masquerade as a vision pass", got.VisibleText)
	}

	// ApplyClipVision records the on-screen text, a grounded brand, and (here) a taxonomy tag. era is
	// passed 0, so the era set by UpdateClipClassification above (1994) must SURVIVE — the CASE guard, not a
	// blanket overwrite. It overwrites the text-grounded brand above, which is fine — both are
	// grounded writers of the same column.
	if err := s.ApplyClipVision(ctx, c.Hash, c.Path, "Brightfield's", "BRIGHTFIELD'S CRUNCHLINGS", 0, []string{"cereal"}, now); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetClip(ctx, c.Hash)
	if got.Brand != "Brightfield's" || got.VisibleText != "BRIGHTFIELD'S CRUNCHLINGS" {
		t.Errorf("vision facts = {brand:%q visible:%q}, want them recorded", got.Brand, got.VisibleText)
	}
	if got.Era != 1994 {
		t.Errorf("era = %d after a vision write with era=0, want 1994 preserved — the CASE guard must not blank an existing era", got.Era)
	}
	if got.Category != "cereal" || len(got.AssertedTags) != 1 || got.AssertedTags[0] != "cereal" {
		t.Errorf("vision taxonomy = category %q / asserted %v, want cereal / [cereal]", got.Category, got.AssertedTags)
	}
	if err := s.ApplyClipVision(ctx, c.Hash, c.Path, "Uncommitted", "SHOULD ROLL BACK", 0, []string{"not-a-live-taxon"}, now); !errors.Is(err, ErrTaxonConflict) {
		t.Fatalf("invalid vision taxonomy error = %v, want ErrTaxonConflict", err)
	}
	got, _ = s.GetClip(ctx, c.Hash)
	if got.Brand != "Brightfield's" || got.VisibleText != "BRIGHTFIELD'S CRUNCHLINGS" {
		t.Errorf("invalid vision taxonomy partially committed facts: brand=%q text=%q", got.Brand, got.VisibleText)
	}

	// ⚠ The load-bearing property: a re-sync (UpsertClip) must NOT clobber the job-written columns.
	// The scan re-upserts every file it finds carrying a ZERO transcript/brand — if any of these
	// rode UpsertClip's DO UPDATE list, this upsert would wipe the work above and re-trigger Whisper
	// / a paid vision call on the next pass. This is the same discipline the language/held/counter
	// columns already pin; without it a green suite would hide the exact regression 00038 guards.
	resync := c
	resync.Transcript, resync.Brand, resync.VisibleText = "", "", ""
	if err := s.UpsertClip(ctx, resync); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetClip(ctx, c.Hash)
	if got.Transcript != "buy our cereal today" {
		t.Errorf("transcript = %q after a re-sync, want it PRESERVED — UpsertClip must omit transcript from DO UPDATE", got.Transcript)
	}
	if got.Brand != "Brightfield's" || got.VisibleText != "BRIGHTFIELD'S CRUNCHLINGS" {
		t.Errorf("vision facts lost on re-sync {brand:%q visible:%q} — UpsertClip must omit them from DO UPDATE", got.Brand, got.VisibleText)
	}
}

// testClipCounts pins the count queries against the listing they replaced.
//
// ⚠ Every assertion compares COUNT(*) against len(ListClips(sameFilter)) rather than a literal.
// That is the whole point: the counts exist to avoid materialising rows, so the only property
// worth pinning is that they still answer the SAME question as the listing. A hard-coded number
// would keep passing if the two predicates drifted apart, which is the one failure mode here.
func testClipCounts(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()

	seed := func(id, source string, held bool, era int) {
		c := sampleClip(id, id+".mp4", clips.Commercial, era, clips.Kids, "toys")
		c.Source = source
		c.Held = held
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	seed("a1", "youtube", false, 1990)
	seed("a2", "youtube", false, 1991)
	seed("a3", "archive", false, 0) // untagged: era 0
	seed("a4", "archive", true, 1992)
	seed("a5", "", false, 1993)

	filters := map[string]ClipFilter{
		"catalog":  {},
		"held":     {HeldOnly: true},
		"untagged": {UntaggedOnly: true},
		"by-kind":  {Role: clips.Commercial},
	}
	for name, f := range filters {
		listed, err := s.ListClips(ctx, f)
		if err != nil {
			t.Fatalf("%s list: %v", name, err)
		}
		got, err := s.CountClips(ctx, f)
		if err != nil {
			t.Fatalf("%s count: %v", name, err)
		}
		if got != len(listed) {
			t.Errorf("CountClips(%s) = %d, but ListClips returned %d — the two predicates have drifted",
				name, got, len(listed))
		}
	}

	// The per-source rollup must agree with the catalog total, or the Sources page's "N sources ·
	// M clips" line contradicts itself.
	bySource, err := s.CountClipsBySource(ctx, ClipFilter{})
	if err != nil {
		t.Fatal(err)
	}
	sum := 0
	for _, n := range bySource {
		sum += n
	}
	total, _ := s.CountClips(ctx, ClipFilter{})
	if sum != total {
		t.Errorf("per-source counts sum to %d but the catalog holds %d — a clip vanished from the rollup", sum, total)
	}
	if bySource["youtube"] != 2 {
		t.Errorf("youtube = %d, want 2", bySource["youtube"])
	}
	// ⚠ The empty source must survive as its own bucket. `source` is free text, so an unknown or
	// blank value is possible, and dropping it would silently lose clips from a page whose whole
	// job is accounting for where they came from.
	if bySource[""] != 1 {
		t.Errorf("blank source = %d, want the 1 seeded clip — an unattributed clip must not vanish", bySource[""])
	}
	// Held is excluded by default, exactly as in the listing.
	if bySource["archive"] != 1 {
		t.Errorf("archive = %d, want 1 (the held clip is not in the catalog)", bySource["archive"])
	}
}

// testClipLicense pins that a clip's declared licence round-trips on BOTH backends, and that an
// absent one stays absent. ⚠ Empty means UNKNOWN, never "public domain" — ~92% of archive.org
// items declare none, so the empty case is the common one and must not acquire a default.
func testClipLicense(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	ctx := context.Background()
	s := newStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	licensed := Clip{Clip: clips.Clip{
		Hash: "licensed.mp4",
		Path: "licensed.mp4", Name: "Licensed", Role: clips.Commercial, DurationMs: 30000,
		License: "https://creativecommons.org/publicdomain/zero/1.0/",
	}, UpdatedAt: now}
	unknown := Clip{Clip: clips.Clip{
		Hash: "unknown.mp4",
		Path: "unknown.mp4", Name: "Unknown", Role: clips.Commercial, DurationMs: 30000,
	}, UpdatedAt: now}
	for _, c := range []Clip{licensed, unknown} {
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.GetClip(ctx, "licensed.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if got.License != licensed.License {
		t.Errorf("licence = %q, want %q", got.License, licensed.License)
	}
	if got, err = s.GetClip(ctx, "unknown.mp4"); err != nil {
		t.Fatal(err)
	}
	if got.License != "" {
		t.Errorf("a clip with no declared licence has %q, want empty", got.License)
	}
}

// testClipNameSource pins that a name's provenance round-trips on BOTH backends and travels with
// the name on a re-upsert (#1988), and that a writer which records none stores 'unknown', the same
// value migration 00134 gives a row it cannot classify.
func testClipNameSource(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	ctx := context.Background()
	s := newStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	named := Clip{Clip: clips.Clip{
		Hash: "named.mp4", Path: "named.mp4", Name: "Widgetmax Ad 1991", NameSource: clips.NameFromFilename,
		Role: clips.Commercial, DurationMs: 30000,
	}, UpdatedAt: now}
	unrecorded := Clip{Clip: clips.Clip{
		Hash: "unrecorded.mp4", Path: "unrecorded.mp4", Name: "Unrecorded", Role: clips.Commercial, DurationMs: 30000,
	}, UpdatedAt: now}
	for _, c := range []Clip{named, unrecorded} {
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	for hash, want := range map[string]clips.NameSource{
		"named.mp4": clips.NameFromFilename, "unrecorded.mp4": clips.NameFromUnknown,
	} {
		got, err := s.GetClip(ctx, hash)
		if err != nil {
			t.Fatal(err)
		}
		if got.NameSource != want {
			t.Errorf("%s name source = %q, want %q", hash, got.NameSource, want)
		}
	}

	// A sidecar title found by a later scan replaces the name AND its provenance.
	named.Name, named.NameSource = "Fizzbolt Summer Sale", clips.NameFromSidecar
	if err := s.UpsertClip(ctx, named); err != nil {
		t.Fatal(err)
	}
	listed, err := s.ListClips(ctx, ClipFilter{Hashes: []string{"named.mp4"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Name != "Fizzbolt Summer Sale" || listed[0].NameSource != clips.NameFromSidecar {
		t.Fatalf("after re-upsert = %+v, want the sidecar title with its provenance", listed)
	}

	// An operator rename (#1990) writes the name and 'curated' together; a missing clip is ErrNotFound.
	rename := "Fizzbolt Midnight Special"
	if err := s.ApplyOperatorClipEdit(ctx, OperatorClipEdit{Hash: "named.mp4", Name: &rename, At: now}); err != nil {
		t.Fatal(err)
	}
	renamed, err := s.GetClip(ctx, "named.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Name != "Fizzbolt Midnight Special" || renamed.NameSource != clips.NameFromCurated {
		t.Fatalf("after rename = %q (%q), want the curated name", renamed.Name, renamed.NameSource)
	}
	nobody := "Nobody"
	if err := s.ApplyOperatorClipEdit(ctx, OperatorClipEdit{Hash: "missing.mp4", Name: &nobody, At: now}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename of a missing clip = %v, want ErrNotFound", err)
	}
}

// testClipHeld covers the clip lifecycle on BOTH backends: a held clip is recorded but is not in
// the playable catalog, ordinary storage can only add a hold, and only confirmed composite repair
// can use the narrowly constrained release capability. Non-composite publication belongs to the
// terminal applied-admission transaction.
//
// ⚠ The first assertion is the property the whole lifecycle rests on. Pod assembly, coverage, the
// filler-list builder and the catalog listing all read through ListClips with a zero filter, so if
// held clips were not excluded THERE, every untagged unreviewed download would air.
func testClipHeld(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	ctx := context.Background()
	s := newStore(t)
	at := time.Now().UTC().Truncate(time.Second)

	filed := Clip{Clip: clips.Clip{
		Hash: "filed.mp4",
		Path: "filed.mp4", Name: "Filed", Role: clips.Commercial, DurationMs: 30000,
		Era: 1990, Audience: clips.Kids, Category: "toys",
	}, UpdatedAt: at}
	held := Clip{Clip: clips.Clip{
		Hash: "held.mp4",
		Path: "held.mp4", Name: "Held", Role: clips.Commercial, DurationMs: 30000,
		Era: 1990, Audience: clips.Kids, Category: "toys", Held: true,
	}, UpdatedAt: at}
	for _, c := range []Clip{filed, held} {
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}

	// ⚠ A ZERO filter is what pod assembly passes. A held clip must not be in this answer.
	got, err := s.ListClips(ctx, ClipFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range got {
		if c.Path == "held.mp4" {
			t.Fatal("a HELD clip came back from a zero-filter ListClips — pod assembly reads " +
				"exactly this, so an unreviewed clip would air")
		}
	}
	if len(got) != 1 {
		t.Fatalf("catalog has %d clips, want 1 (the filed one)", len(got))
	}

	// The review queue is the inverse, and it is how Incoming finds its work.
	queue, err := s.ListClips(ctx, ClipFilter{HeldOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(queue) != 1 || queue[0].Path != "held.mp4" {
		t.Fatalf("HeldOnly returned %d clips, want just held.mp4", len(queue))
	}

	// ⚠ THE trap this lifecycle has to survive: `clips` is a synced CACHE, so the folder scan
	// re-upserts every file it finds with held=false. If `held` rode along in UpsertClip's DO
	// UPDATE list, one scan pass would file every held clip — emptying the review queue into live
	// channels with no operator action and nothing in the logs.
	rescan := held
	rescan.Held = false
	if err := s.UpsertClip(ctx, rescan); err != nil {
		t.Fatal(err)
	}
	after, err := s.ListClips(ctx, ClipFilter{HeldOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 1 {
		t.Fatal("a re-scan FILED a held clip — UpsertClip must omit `held` from its DO UPDATE " +
			"list, exactly as it omits the removal tombstone")
	}
	// The ordinary release capability cannot publish a non-composite, even when a caller asks.
	if n, err := s.ReleaseCompositeHolds(ctx, []string{"held.mp4"}, at); err != nil || n != 0 {
		t.Fatalf("release non-composite = %d, %v; want 0", n, err)
	}
	stillHeld, err := s.GetClip(ctx, "held.mp4")
	if err != nil || !stillHeld.Held {
		t.Fatalf("non-composite release bypassed admission: clip=%+v err=%v", stillHeld, err)
	}

	// Holding a playable clip is deliberately one-way.
	if _, err := s.HoldClips(ctx, []string{"filed.mp4"}, at); err != nil {
		t.Fatal(err)
	}
	catalog, err := s.ListClips(ctx, ClipFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog) != 0 {
		t.Fatalf("after holding both clips, catalog has %d clips, want 0", len(catalog))
	}
	withdrawn, err := s.GetClip(ctx, "filed.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if !withdrawn.Held {
		t.Errorf("withdrawn clip = held:%v, want true", withdrawn.Held)
	}

	// Composite release is retained solely to finish lineage repair. The WHERE clause itself owns
	// the constraint, so a caller cannot widen it accidentally.
	if err := s.SetClipComposite(ctx, "held.mp4", true, at); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ReleaseCompositeHolds(ctx, []string{"held.mp4"}, at); err != nil || n != 1 {
		t.Fatalf("release composite = %d, %v; want 1", n, err)
	}
	released, err := s.GetClip(ctx, "held.mp4")
	if err != nil || released.Held {
		t.Fatalf("released composite = held:%v err=%v, want false", released.Held, err)
	}
}

// testClipPaging covers the catalog's paging, sorting and widened search (§10 V51d) on BOTH
// backends.
//
// ⚠ **The centrepiece is the CONCATENATION PROPERTY**: for every sort key, both directions, at
// several page sizes, all pages concatenated must equal the unpaginated list exactly. One
// assertion catches three distinct bugs that are individually easy to miss — a missing tie-break
// (a row appears on two pages and another vanishes), an off-by-one offset, and a per-dialect
// collation difference — and it catches them on whichever backend has them.
//
// ⚠ **The fixture is load-bearing in two specific ways.** It contains deliberate TIES on every
// tieable column, because a total order is untestable against distinct values; and it contains
// CASE-MIXED names, because SQLite's BINARY collation puts 'Z' before 'a' while Postgres's locale
// collation does not — so a missing `LOWER()` fails on exactly one backend, which is the class
// `make test-pg` exists to catch.
func testClipPaging(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()

	// ⚠ Names deliberately straddle the case boundary. Under SQLite's BINARY collation every
	// capital sorts before every lowercase ('Z' = 90 < 'a' = 97); under Postgres's locale
	// collation they interleave. `LOWER(name)` is what makes the two agree, and these rows are
	// what prove it: an implementation without it orders "Zeppelin Ad" and "apple juice"
	// differently on the two backends while every other assertion here still passes.
	type row struct {
		id       string
		name     string
		duration int64
		plays    int64
		created  int64
	}
	rows := []row{
		{"p1", "apple juice", 30000, 5, 1_700_000_100},
		{"p2", "Zeppelin Ad", 30000, 5, 1_700_000_200}, // ties p1 on duration/plays
		{"p3", "banana split", 15000, 0, 1_700_000_300},
		{"p4", "Banana bread", 15000, 0, 1_700_000_300}, // ties p3 on EVERYTHING, created included
		{"p5", "cereal, morning", 60000, 12, 1_700_000_400},
		{"p6", "Cereal, evening", 45000, 12, 1_700_000_500},
		{"p7", "zzz last", 5000, 1, 1_700_000_600},
		{"p8", "AAA first", 90000, 99, 1_700_000_700},
		{"p9", "middle of the road", 30000, 5, 1_700_000_800},
	}
	for _, r := range rows {
		c := sampleClip(r.id, r.name, clips.Commercial, 1990, clips.Kids, "toys")
		c.DurationMs = r.duration
		c.PlayCount = r.plays
		c.CreatedAt = time.Unix(r.created, 0).UTC()
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}

	sorts := []ClipSort{"", ClipSortName, ClipSortDuration, ClipSortAdded, ClipSortPlays}

	t.Run("PagesConcatenateToTheWholeList", func(t *testing.T) {
		for _, sort := range sorts {
			for _, desc := range []bool{false, true} {
				full, err := s.ListClips(ctx, ClipFilter{Sort: sort, Desc: desc})
				if err != nil {
					t.Fatalf("sort %q desc=%v: %v", sort, desc, err)
				}
				want := clipHashes(full)
				for _, size := range []int{1, 2, 3, 4, 7, 100} {
					var got []string
					for offset := 0; ; offset += size {
						page, err := s.ListClips(ctx, ClipFilter{Sort: sort, Desc: desc, Limit: size, Offset: offset})
						if err != nil {
							t.Fatalf("sort %q desc=%v page@%d: %v", sort, desc, offset, err)
						}
						if len(page) == 0 {
							break
						}
						if len(page) > size {
							t.Fatalf("sort %q: page of %d rows exceeds limit %d", sort, len(page), size)
						}
						got = append(got, clipHashes(page)...)
						if offset > len(rows)*2 { // a paranoid stop, so a broken LIMIT cannot loop forever
							t.Fatalf("sort %q: paging did not terminate", sort)
						}
					}
					if !sameHashes(got, want) {
						t.Errorf("sort %q desc=%v size %d: pages concatenate to\n  %v\nbut the unpaginated list is\n  %v\n"+
							"— a duplicated or dropped row means the ORDER BY is not a TOTAL order",
							sort, desc, size, got, want)
					}
				}
			}
		}
	})

	t.Run("DescendingIsTheExactReverse", func(t *testing.T) {
		for _, sort := range sorts {
			asc, err := s.ListClips(ctx, ClipFilter{Sort: sort})
			if err != nil {
				t.Fatal(err)
			}
			desc, err := s.ListClips(ctx, ClipFilter{Sort: sort, Desc: true})
			if err != nil {
				t.Fatal(err)
			}
			a, d := clipHashes(asc), clipHashes(desc)
			for i := range a {
				if a[i] != d[len(d)-1-i] {
					t.Errorf("sort %q: descending is not the reverse of ascending (%v vs %v) — the tie-break "+
						"does not flip with the sort", sort, a, d)
					break
				}
			}
		}
	})

	// ⚠ THE dialect assertion. Without `LOWER(name)` this passes on one backend and fails on the
	// other, which is the entire reason the store conformance suite runs twice.
	t.Run("NameSortsCaseInsensitivelyOnBothBackends", func(t *testing.T) {
		got, err := s.ListClips(ctx, ClipFilter{Sort: ClipSortName})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"p8", "p1", "p4", "p3", "p6", "p5", "p9", "p2", "p7"}
		if !sameHashes(clipHashes(got), want) {
			t.Errorf("name order = %v, want %v — 'Zeppelin Ad' after 'middle of the road' and "+
				"'AAA first' before 'apple juice' only hold when the column is LOWER()ed",
				clipHashes(got), want)
		}
	})

	t.Run("UnknownSortIsAnErrorNotAFallback", func(t *testing.T) {
		if _, err := s.ListClips(ctx, ClipFilter{Sort: "; DROP TABLE clips"}); !errors.Is(err, ErrUnknownClipSort) {
			t.Errorf("unknown sort returned %v, want ErrUnknownClipSort — a silent fall-back to the "+
				"default order makes a broken sort control look like a UI glitch", err)
		}
	})

	t.Run("CountIgnoresLimitOffsetAndSort", func(t *testing.T) {
		total, err := s.CountClips(ctx, ClipFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if total != len(rows) {
			t.Fatalf("catalog total = %d, want %d", total, len(rows))
		}
		paged, err := s.CountClips(ctx, ClipFilter{Limit: 2, Offset: 4, Sort: ClipSortPlays, Desc: true})
		if err != nil {
			t.Fatal(err)
		}
		if paged != total {
			t.Errorf("CountClips with a page = %d, want %d — the total is 'how many match', not "+
				"'how many are on this page', or the pager reports 'showing 1-2 of 2'", paged, total)
		}
	})

	t.Run("OffsetPastTheEndIsEmpty", func(t *testing.T) {
		got, err := s.ListClips(ctx, ClipFilter{Sort: ClipSortName, Limit: 5, Offset: 500})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Errorf("offset past the end returned %d rows, want none", len(got))
		}
	})

	// ⚠ Offset with no limit must be IGNORED rather than emulated: sqlite rejects a bare OFFSET,
	// so an implementation that renders one errors on one backend only.
	t.Run("OffsetWithoutLimitIsIgnored", func(t *testing.T) {
		got, err := s.ListClips(ctx, ClipFilter{Offset: 3})
		if err != nil {
			t.Fatalf("offset with no limit: %v", err)
		}
		if len(got) != len(rows) {
			t.Errorf("got %d rows, want the whole catalog (%d) — a page with no size is not a page", len(got), len(rows))
		}
	})

	t.Run("HashesReadsExactlyTheAskedForClips", func(t *testing.T) {
		got, err := s.ListClips(ctx, ClipFilter{Hashes: []string{"p3", "p8", "not-a-clip"}})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 {
			t.Fatalf("got %d clips, want 2 (the unknown hash is simply absent, never an error)", len(got))
		}
		n, err := s.CountClips(ctx, ClipFilter{Hashes: []string{"p3", "p8", "not-a-clip"}})
		if err != nil {
			t.Fatal(err)
		}
		if n != 2 {
			t.Errorf("CountClips over the same hashes = %d, want 2 — the predicate is shared, so it cannot differ", n)
		}
	})
}

// testClipSearchWidened covers the V51d search across name | brand | visible_text | tags, and the
// opt-in transcript (§10 V51d).
//
// ⚠ Every case asserts CountClips alongside ListClips. They share `clipWhere` precisely so a
// search's total cannot disagree with its rows, and an EXISTS that was written as a JOIN would
// break exactly that — a clip with three matching tags counting three times.
func testClipSearchWidened(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()

	named := sampleClip("s1", "Crunchy Flakes 1994", clips.Commercial, 1994, clips.Kids, "cereal")
	branded := sampleClip("s2", "unnamed spot", clips.Commercial, 1994, clips.Kids, "cereal")
	branded.Brand = "Brightfield's"
	seen := sampleClip("s3", "silent visual", clips.Commercial, 1994, clips.Kids, "cereal")
	seen.VisibleText = "VENTOR TOUGH"
	spoken := sampleClip("s4", "chatty spot", clips.Commercial, 1994, clips.Kids, "cereal")
	spoken.Transcript = "every inventor drives a Ventor this weekend"
	for _, c := range []Clip{named, branded, seen, spoken} {
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	// ⚠ A REAL slug from the seeded forest, tagged through the real writer — a hand-inserted
	// clip_tags row would not carry the rollups, and the search must match those too.
	if err := s.SetClipTags(ctx, "s1", []string{"cereal"}); err != nil {
		t.Fatal(err)
	}

	hits := func(t *testing.T, f ClipFilter) []string {
		t.Helper()
		got, err := s.ListClips(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		n, err := s.CountClips(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		if n != len(got) {
			t.Errorf("CountClips = %d but ListClips returned %d for %+v — the shared predicate has drifted", n, len(got), f)
		}
		return clipHashes(got)
	}

	t.Run("MatchesName", func(t *testing.T) {
		if got := hits(t, ClipFilter{Query: "crunchy"}); !sameHashes(got, []string{"s1"}) {
			t.Errorf("name search = %v, want [s1]", got)
		}
	})
	t.Run("MatchesBrand", func(t *testing.T) {
		if got := hits(t, ClipFilter{Query: "brightfield"}); !sameHashes(got, []string{"s2"}) {
			t.Errorf("brand search = %v, want [s2] — a catalog that cannot find a clip by its "+
				"advertiser is a search box that looks broken", got)
		}
	})
	t.Run("MatchesVisibleText", func(t *testing.T) {
		if got := hits(t, ClipFilter{Query: "ventor tough"}); !sameHashes(got, []string{"s3"}) {
			t.Errorf("visible-text search = %v, want [s3]", got)
		}
	})
	t.Run("MatchesTags", func(t *testing.T) {
		if got := hits(t, ClipFilter{Query: "cereal"}); !sameHashes(got, []string{"s1"}) {
			t.Errorf("tag search = %v, want [s1] exactly ONCE — a JOIN here would return the clip "+
				"per matching tag and make the total disagree with the rows", got)
		}
	})
	// ⚠ The transcript is opt-in, and this pair is what proves the flag does something. "inventor"
	// contains "ventor", which is also the noise argument for keeping it opt-in.
	t.Run("TranscriptOnlyWhenAskedFor", func(t *testing.T) {
		if got := hits(t, ClipFilter{Query: "weekend"}); len(got) != 0 {
			t.Errorf("default search matched the transcript (%v) — it is kilobytes per clip and the "+
				"noisiest column; it must be opt-in", got)
		}
		if got := hits(t, ClipFilter{Query: "weekend", QueryTranscript: true}); !sameHashes(got, []string{"s4"}) {
			t.Errorf("transcript search = %v, want [s4]", got)
		}
	})
}

// testClipTopLevelOnly pins the composite-as-container listing (§10 V51d).
//
// ⚠ The load-bearing half is the SECOND assertion: the ZERO filter must still return segments.
// TopLevelOnly is opt-in because pod assembly reads through that zero filter, and segments are
// the airable clips — an opt-out would delete every split-out advert from every channel's breaks.
func testClipTopLevelOnly(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()

	brk := sampleClip("brk", "WKTL break 1996", clips.Commercial, 1996, clips.General, "")
	brk.IsComposite = true
	standalone := sampleClip("solo", "a single advert", clips.Commercial, 1996, clips.General, "toys")
	segA := sampleClip("seg-a", "advert 1", clips.Commercial, 1996, clips.General, "toys")
	segA.ParentHash = "brk"
	segB := sampleClip("seg-b", "advert 2", clips.Commercial, 1996, clips.General, "toys")
	segB.ParentHash = "brk"
	for _, c := range []Clip{brk, standalone, segA, segB} {
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}

	zero, err := s.ListClips(ctx, ClipFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if got := clipHashes(zero); !sameHashes(got, []string{"seg-a", "seg-b", "solo"}) {
		t.Errorf("zero filter = %v, want the two SEGMENTS and the standalone clip (the composite is "+
			"excluded, its segments are what air)", got)
	}

	top, err := s.ListClips(ctx, ClipFilter{TopLevelOnly: true, IncludeComposites: true, Sort: ClipSortName})
	if err != nil {
		t.Fatal(err)
	}
	if got := clipHashes(top); !sameHashes(got, []string{"solo", "brk"}) {
		t.Errorf("top-level listing = %v, want [solo brk] — a break paginates as ONE container row", got)
	}

	// Expanding a break loads its segments, and TopLevelOnly must not silently empty that.
	seg, err := s.ListClips(ctx, ClipFilter{ParentHash: "brk", TopLevelOnly: true, Sort: ClipSortName})
	if err != nil {
		t.Fatal(err)
	}
	if got := clipHashes(seg); !sameHashes(got, []string{"seg-a", "seg-b"}) {
		t.Errorf("lineage read = %v, want both segments — ParentHash wins over TopLevelOnly, or "+
			"expanding a break shows nothing on a break with twenty adverts in it", got)
	}
}

// testClipCreatedAt pins the "recently added" column's single-writer rule (§10 V51d, 00045).
//
// ⚠ The whole point of the column is that a RE-SYNC must not move it. If `created_at` rode
// UpsertClip's DO UPDATE list, every clip would read as "just added" after each folder scan and
// the sort would be worthless — a failure with no error and no log line.
func testClipCreatedAt(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()

	arrived := time.Unix(1_700_000_000, 0).UTC()
	c := sampleClip("ca1", "arrived once", clips.Commercial, 1994, clips.Kids, "toys")
	c.CreatedAt = arrived
	c.UpdatedAt = arrived
	if err := s.UpsertClip(ctx, c); err != nil {
		t.Fatal(err)
	}

	// A re-sync: same clip, a later UpdatedAt, and — as the folder scan does — no CreatedAt at all.
	rescanned := sampleClip("ca1", "arrived once", clips.Commercial, 1994, clips.Kids, "toys")
	rescanned.UpdatedAt = arrived.Add(48 * time.Hour)
	if err := s.UpsertClip(ctx, rescanned); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetClip(ctx, "ca1")
	if err != nil {
		t.Fatal(err)
	}
	if !got.CreatedAt.Equal(arrived) {
		t.Errorf("created_at = %v after a re-sync, want %v — the scan supplies a fresh timestamp "+
			"every pass, so this column must be absent from the DO UPDATE list", got.CreatedAt, arrived)
	}
	if !got.UpdatedAt.Equal(arrived.Add(48 * time.Hour)) {
		t.Errorf("updated_at = %v, want the re-sync's timestamp — it is the column that DOES ride", got.UpdatedAt)
	}

	// A writer that never heard of the column (every pre-V51d call site) still gets an honest
	// value rather than a 0 that sorts to the far end of "recently added" forever.
	fresh := sampleClip("ca2", "no created_at supplied", clips.Commercial, 1994, clips.Kids, "toys")
	fresh.UpdatedAt = arrived
	if err := s.UpsertClip(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	got2, err := s.GetClip(ctx, "ca2")
	if err != nil {
		t.Fatal(err)
	}
	if !got2.CreatedAt.Equal(arrived) {
		t.Errorf("created_at = %v with none supplied, want the UpdatedAt fallback (%v)", got2.CreatedAt, arrived)
	}
}
