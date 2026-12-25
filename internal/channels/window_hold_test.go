package channels_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/playout/timeline"
)

// The accepted window does not move when library facts change (#4140 step 1). On the install a
// series being rewritten through the day (remux upgrades adding a second item for an episode,
// runtimes re-read a few milliseconds apart) re-dealt the window on air at every reconcile: the
// programme on air changed under the viewer, and each reconcile recorded the new arrangement from
// the anchor to now, so the ledger marked most of the pool as aired. Inside a window a reconcile
// only heals an item that has vanished; a fact that leaves every programme airable moves nothing.
func TestReconcile_LibraryFactsDoNotMoveTheWindowOnAir(t *testing.T) {
	const show = provision.Key("series:tvdb:90000601")
	for _, tc := range []struct {
		name string
		edit func(avail runtimeAvail, onAir []schedule.Slot)
	}{
		{"an episode's runtime is read 25 ms longer", func(avail runtimeAvail, window []schedule.Slot) {
			later := programIDs(window)[len(programIDs(window))-1]
			for i, p := range avail.series[show] {
				if p.LibraryItemID == later {
					avail.series[show][i].DurationMs += 25
				}
			}
		}},
		{"a remux upgrade adds a second item for an episode", func(avail runtimeAvail, _ []schedule.Slot) {
			dup := avail.series[show][9]
			dup.LibraryItemID += "-remux"
			avail.series[show] = append(avail.series[show], dup)
		}},
		{"an episode joins the show", func(avail runtimeAvail, _ []schedule.Slot) {
			avail.series[show] = append(avail.series[show], schedule.ResolvedProgram{
				LibraryItemID: "show1-e61", DurationMs: (30 * time.Minute).Milliseconds(), Season: 1, Episode: 61,
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries, avail := twoRotatingShows(show)
			st := newStore(t)
			now := time.Unix(1_800_000_000, 0).UTC() // 08:00 UTC, mid-window
			e := recencyEngine(t, st, avail, &now)
			seedShuffleChannel(t, st, "wh", entries)

			before := reconcileDesired(t, e, st, "wh")
			tc.edit(avail, before.Desired)
			now = now.Add(2 * time.Hour) // a later sweep, same window
			after := reconcileDesired(t, e, st, "wh")

			if !after.PlayoutAnchor.Equal(before.PlayoutAnchor) {
				t.Fatalf("fixture: the window turned (%v -> %v)", before.PlayoutAnchor, after.PlayoutAnchor)
			}
			end := before.PlayoutAnchor.Add(24 * time.Hour)
			was := programmes(before.Desired, before.PlayoutAnchor, end)
			is := programmes(after.Desired, after.PlayoutAnchor, end)
			if fmt.Sprint(was) != fmt.Sprint(is) {
				t.Errorf("the window on air moved:\n before %v\n after  %v", was, is)
			}

			// The ledger holds one row per programme that started on the arrangement on air, and
			// nothing the replaced arrangement would have aired. The sweep after the edit is the
			// one that records it, walking whatever cycle it finds accepted from the anchor.
			now = now.Add(15 * time.Minute)
			reconcileDesired(t, e, st, "wh")
			ledger, err := st.LastScheduledByChannel(context.Background(), "wh", now.Add(time.Second))
			if err != nil {
				t.Fatal(err)
			}
			started := programmes(before.Desired, before.PlayoutAnchor, now.Add(time.Nanosecond))
			for _, b := range started {
				if at, ok := ledger[b.id]; !ok || !at.Equal(b.start) {
					t.Errorf("%s started at %v; the ledger has %v (present %v)", b.id, b.start, at, ok)
				}
			}
			if len(ledger) != len(started) {
				t.Errorf("the ledger holds %d programmes, want the %d that started: %v", len(ledger), len(started), ledger)
			}
		})
	}
}

// An operator's edit takes effect at once, from the programme after the one on air: what has aired
// and what is on air stay put (so the ledger keeps one row per programme started and the stream
// is not restarted), and the rest of the window is the new deal, without a programme that already
// aired today.
func TestReconcile_AnEditReDealsAfterTheProgrammeOnAir(t *testing.T) {
	entries, avail := films(20, 2*time.Hour) // a 40 h pool on a 24 h window
	st := newStore(t)
	now := time.Unix(1_800_000_000, 0).UTC().Add(30 * time.Minute) // 08:30 UTC, mid-window
	e := recencyEngine(t, st, avail, &now)
	seedShuffleChannel(t, st, "ed", entries)
	before := reconcileDesired(t, e, st, "ed")

	now = now.Add(5 * time.Hour)
	end := before.PlayoutAnchor.Add(24 * time.Hour)
	upcoming := programmes(before.Desired, before.PlayoutAnchor, end)
	var removed string
	for _, b := range upcoming {
		if b.start.After(now.Add(4 * time.Hour)) {
			removed = b.id
			break
		}
	}
	if removed == "" {
		t.Fatal("fixture: nothing airs late in the window")
	}
	ch, err := st.GetChannel(context.Background(), "ed")
	if err != nil {
		t.Fatal(err)
	}
	var kept []schedule.LineupEntry
	for _, entry := range ch.Lineup {
		if avail.movies[entry.Key].LibraryItemID != removed {
			kept = append(kept, entry)
		}
	}
	ch.Lineup = kept
	if _, err := st.SaveChannel(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	after := reconcileDesired(t, e, st, "ed")

	for at := now; at.Before(now.Add(timeline.OnAirLookahead)); at = at.Add(time.Second) {
		if got, want := timeline.AiringAt(after.Desired, after.PlayoutAnchor, at), timeline.AiringAt(before.Desired, before.PlayoutAnchor, at); got != want {
			t.Fatalf("at +%v the edit changed what is on air: %+v, was %+v", at.Sub(now), got, want)
		}
	}
	aired := map[string]bool{}
	for _, b := range programmes(before.Desired, before.PlayoutAnchor, now.Add(time.Nanosecond)) {
		aired[b.id] = true
	}
	afterOnAir := programmes(after.Desired, after.PlayoutAnchor, end)
	for _, b := range afterOnAir {
		if b.id == removed {
			t.Errorf("%s was taken out of the lineup but still airs at %v", removed, b.start)
		}
		if aired[b.id] && b.start.After(now) {
			t.Errorf("%s aired earlier today and airs again at %v", b.id, b.start)
		}
	}

	now = now.Add(15 * time.Minute)
	reconcileDesired(t, e, st, "ed")
	ledger, err := st.LastScheduledByChannel(context.Background(), "ed", now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger) != len(aired) {
		t.Errorf("the ledger holds %d programmes, want the %d that started: %v", len(ledger), len(aired), ledger)
	}
}

// A programme whose file goes away is healed where it stands: a re-identified film takes its new
// item, and one that is gone becomes a placeholder at its runtime. Nothing else in the window moves.
func TestReconcile_AVanishedProgrammeIsHealedInPlace(t *testing.T) {
	entries, avail := films(20, 2*time.Hour)
	st := newStore(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	e := recencyEngine(t, st, avail, &now)
	seedShuffleChannel(t, st, "hl", entries)
	before := reconcileDesired(t, e, st, "hl")

	keyOf := map[string]provision.Key{}
	for k, p := range avail.movies {
		keyOf[p.LibraryItemID] = k
	}
	later := programIDs(before.Desired)
	reidentified, gone := later[len(later)-1], later[len(later)-2]
	p := avail.movies[keyOf[reidentified]]
	p.LibraryItemID = reidentified + "-new"
	avail.movies[keyOf[reidentified]] = p
	delete(avail.movies, keyOf[gone])

	now = now.Add(time.Hour)
	after := reconcileDesired(t, e, st, "hl")
	if len(after.Desired) != len(before.Desired) || !after.PlayoutAnchor.Equal(before.PlayoutAnchor) {
		t.Fatalf("the window was re-dealt: %d slots from %v, was %d from %v",
			len(after.Desired), after.PlayoutAnchor, len(before.Desired), before.PlayoutAnchor)
	}
	for i, s := range after.Desired {
		was := before.Desired[i]
		switch {
		case was.LibraryItemID == reidentified:
			if s.LibraryItemID != reidentified+"-new" || s.DurationMs != was.DurationMs {
				t.Errorf("re-identified film healed to %+v", s)
			}
		case was.LibraryItemID == gone:
			if s.Kind != schedule.SlotFiller || s.Key != was.Key || s.DurationMs != was.DurationMs {
				t.Errorf("a film that is gone healed to %+v, want a placeholder at its runtime", s)
			}
		case s != was:
			t.Errorf("slot %d moved: %+v, was %+v", i, s, was)
		}
	}

	// The film comes back (a mount that dropped out for one sweep): its slot airs it again.
	avail.movies[keyOf[gone]] = schedule.ResolvedProgram{LibraryItemID: gone, DurationMs: (2 * time.Hour).Milliseconds()}
	now = now.Add(15 * time.Minute)
	back := reconcileDesired(t, e, st, "hl")
	for i, s := range back.Desired {
		if was := before.Desired[i]; was.LibraryItemID == gone && s != was {
			t.Errorf("a film that came back airs as %+v, want its slot back: %+v", s, was)
		}
	}
}

// A window dealt while none of the channel's titles had a readable file (an upgrade from before Loomarr
// read its own folders, a mount down as the window turned) has nothing in it to keep: the channel
// airs from the reconcile that finds the files, not from the next window.
func TestReconcile_AWindowDealtUnreadIsNotKept(t *testing.T) {
	// A lineup entry carries no runtime, as an approval binds it.
	filmEntries, filmAvail := films(20, 2*time.Hour)
	for i := range filmEntries {
		filmEntries[i].DurationMs = 0
	}
	showEntries, showAvail := twoRotatingShows("series:tvdb:90000601")
	for _, tc := range []struct {
		name    string
		entries []schedule.LineupEntry
		files   runtimeAvail
	}{
		{"shows", showEntries, showAvail},
		{"films", filmEntries, filmAvail},
		{"shows and a film", append(slices.Clone(showEntries), filmEntries[0]),
			runtimeAvail{series: showAvail.series, movies: filmAvail.movies}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			avail := runtimeAvail{movies: maps.Clone(tc.files.movies), series: maps.Clone(tc.files.series)}
			st := newStore(t)
			now := time.Unix(1_800_000_000, 0).UTC()
			e := recencyEngine(t, st, avail, &now)
			seedShuffleChannel(t, st, "nt", tc.entries)
			reconcileDesired(t, e, st, "nt")

			clear(avail.movies)
			clear(avail.series)
			now = now.Add(24 * time.Hour) // the window turns with nothing readable
			dark := reconcileDesired(t, e, st, "nt")
			if len(programIDs(dark.Desired)) != 0 {
				t.Fatalf("fixture: programmes %v, want none", programIDs(dark.Desired))
			}

			maps.Copy(avail.movies, tc.files.movies)
			maps.Copy(avail.series, tc.files.series)
			now = now.Add(time.Hour) // the same window
			back := reconcileDesired(t, e, st, "nt")
			aired := programmes(back.Desired, back.PlayoutAnchor, now.Add(6*time.Hour))
			if back.Status != schedule.StatusLive || !back.PlayoutAnchor.Equal(now) || len(aired) < 3 {
				t.Fatalf("%s from %v airing %v, want live from %v", back.Status, back.PlayoutAnchor, aired, now)
			}

			// The window it opened is kept like any other, and nothing is recorded for the dark hour.
			now = now.Add(time.Hour)
			later := reconcileDesired(t, e, st, "nt")
			if fmt.Sprint(later.Desired) != fmt.Sprint(back.Desired) || !later.PlayoutAnchor.Equal(back.PlayoutAnchor) {
				t.Errorf("the window that came back moved: %d slots from %v, was %d from %v",
					len(later.Desired), later.PlayoutAnchor, len(back.Desired), back.PlayoutAnchor)
			}
			ledger, err := st.LastScheduledByChannel(context.Background(), "nt", now.Add(time.Second))
			if err != nil {
				t.Fatal(err)
			}
			for id, at := range ledger {
				if at.After(dark.PlayoutAnchor) && at.Before(back.PlayoutAnchor) {
					t.Errorf("the ledger has %s airing at %v, while the channel had nothing to air", id, at)
				}
			}
		})
	}
}

// Files that can be read but that the channel may not air yet leave such a window as it was, so the
// channel still airs from the reconcile that finds one it may.
func TestReconcile_AWindowDealtUnreadWaitsForATitleItMayAir(t *testing.T) {
	const show = provision.Key("series:tvdb:90000601")
	entries, files := films(20, 2*time.Hour)
	for i := range entries {
		entries[i].DurationMs, entries[i].Genres = 0, []string{"Comedy"}
	}
	shows, episodes := twoRotatingShows(show)
	shows[0].Genres = []string{"Drama"}
	entries = append(entries, shows[0])
	avail := runtimeAvail{movies: maps.Clone(files.movies), series: map[provision.Key][]schedule.ResolvedProgram{show: episodes.series[show]}}

	st := newStore(t)
	now := time.Unix(1_800_000_000, 0).UTC() // 08:00 UTC
	e := recencyEngine(t, st, avail, &now)
	seedShuffleChannel(t, st, "wt", entries)
	ch, err := st.GetChannel(context.Background(), "wt")
	if err != nil {
		t.Fatal(err)
	}
	ch.Policy.Rules = []schedule.SchedulingRule{{
		ID: "drama", When: schedule.WhenPredicate{HourFrom: 9, HourTo: 12}, // after the window is dealt
		What: &schedule.ScopePolicy{Genres: schedule.GenreFilter{Include: []string{"Drama"}}},
	}}
	if _, err := st.SaveChannel(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	reconcileDesired(t, e, st, "wt")
	clear(avail.movies)
	clear(avail.series)
	now = now.Add(24 * time.Hour) // the window turns with nothing readable
	reconcileDesired(t, e, st, "wt")

	maps.Copy(avail.movies, files.movies)
	now = now.Add(time.Hour)
	if waiting := reconcileDesired(t, e, st, "wt"); len(programIDs(waiting.Desired)) != 0 {
		t.Errorf("films outside the rule on air healed into %v", programIDs(waiting.Desired))
	}
	avail.series[show] = episodes.series[show]
	now = now.Add(time.Hour)
	back := reconcileDesired(t, e, st, "wt")
	if aired := programmes(back.Desired, back.PlayoutAnchor, now.Add(3*time.Hour)); len(aired) < 3 || !back.PlayoutAnchor.Equal(now) {
		t.Errorf("airing %v from %v, want the show from %v", aired, back.PlayoutAnchor, now)
	}
}

// A mount that drops out for a while keeps the window it interrupted, even when every programme in it
// has vanished and the first files to come back are not in it.
func TestReconcile_AMountThatComesBackPiecemealKeepsTheWindow(t *testing.T) {
	const show, other = provision.Key("series:tvdb:90000601"), provision.Key("series:tvdb:90000602")
	entries, avail := twoRotatingShows(show)
	st := newStore(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	e := recencyEngine(t, st, avail, &now)
	seedShuffleChannel(t, st, "mt", entries)
	before := reconcileDesired(t, e, st, "mt")

	files := maps.Clone(avail.series)
	inWindow := map[string]bool{}
	for _, id := range programIDs(before.Desired) {
		inWindow[id] = true
	}
	clear(avail.series)
	now = now.Add(time.Minute)
	if gone := reconcileDesired(t, e, st, "mt"); len(programIDs(gone.Desired)) != 0 {
		t.Fatalf("fixture: programmes %v, want every one vanished", programIDs(gone.Desired))
	}
	for _, p := range files[show] {
		if !inWindow[p.LibraryItemID] {
			avail.series[show] = append(avail.series[show], p)
		}
	}
	if len(avail.series[show]) == 0 {
		t.Fatal("fixture: every episode is in the window")
	}
	now = now.Add(time.Minute)
	reconcileDesired(t, e, st, "mt")

	avail.series[show], avail.series[other] = files[show], files[other]
	now = now.Add(time.Minute)
	after := reconcileDesired(t, e, st, "mt")
	if fmt.Sprint(after.Desired) != fmt.Sprint(before.Desired) || !after.PlayoutAnchor.Equal(before.PlayoutAnchor) {
		t.Errorf("the window was re-dealt: %d slots from %v, was %d from %v",
			len(after.Desired), after.PlayoutAnchor, len(before.Desired), before.PlayoutAnchor)
	}
}

// twoRotatingShows is two shows of 60 half-hour episodes: 60 h on a 24 h window, so the window is a
// rotating slice and a change in the pool can change which slice is dealt.
func twoRotatingShows(first provision.Key) ([]schedule.LineupEntry, runtimeAvail) {
	avail := runtimeAvail{series: map[provision.Key][]schedule.ResolvedProgram{}}
	var entries []schedule.LineupEntry
	for s, key := range []provision.Key{first, "series:tvdb:90000602"} {
		for ep := 1; ep <= 60; ep++ {
			avail.series[key] = append(avail.series[key], schedule.ResolvedProgram{
				LibraryItemID: fmt.Sprintf("show%d-e%d", s+1, ep), DurationMs: (30 * time.Minute).Milliseconds(),
				Season: 1, Episode: ep,
			})
		}
		entries = append(entries, schedule.LineupEntry{Key: key, Title: fmt.Sprintf("Show %d", s+1)})
	}
	return entries, avail
}

type started struct {
	id    string
	start time.Time
}

func (s started) String() string { return s.id + "@" + s.start.Format("15:04:05.000") }

// programmes is every programme the cycle, walked from its anchor, starts before `until`.
func programmes(slots []schedule.Slot, anchor, until time.Time) []started {
	var out []started
	for _, b := range timeline.BroadcastsBetween(slots, anchor, anchor, until) {
		if b.Kind == schedule.SlotProgram && b.LibraryItemID != "" && b.Start.Before(until) {
			out = append(out, started{b.LibraryItemID, b.Start})
		}
	}
	return out
}
