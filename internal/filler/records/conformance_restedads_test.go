package records

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/listing"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/pod"
)

// fetched records that a download of a provider's item became the clip.
func (f turnoverFixture) fetched(id, item, hash string, state acquisition.ArtifactState) {
	f.t.Helper()
	f.fetchedFrom("archive:classic", id, item, hash, state)
}

func (f turnoverFixture) fetchedFrom(source, id, item, hash string, state acquisition.ArtifactState) {
	f.t.Helper()
	if err := f.UpsertAcquisitionArtifacts(f.t.Context(), []acquisition.Artifact{{
		ID: id, AcquisitionID: "run-1", SourceID: source, Provider: "archive", RemoteID: item,
		SourceURL: "https://archive.org/details/" + item, MediaPath: id + ".mp4", ClipHash: hash, Gap: "era:1994",
		StagingPath: ".loomarr-acquisitions/run-1/" + id + ".mp4", SidecarPath: id + ".info.json",
		MediaSHA256: strings.Repeat("a", 64), MediaBytes: 1, State: state, CompletedAt: f.t0, UpdatedAt: f.t0,
	}}); err != nil {
		f.t.Fatal(err)
	}
}

// letGo retires a clip at a time and moves its files.
func (f turnoverFixture) letGo(hash string, at time.Time) {
	f.t.Helper()
	if retired, err := f.RetireReadyClip(f.t.Context(), hash, at); err != nil || !retired {
		f.t.Fatalf("RetireReadyClip = %v, %v; want it retired", retired, err)
	}
	if err := f.MarkFilesMoved(f.t.Context(), hash, at); err != nil {
		f.t.Fatal(err)
	}
}

// testListRestedAds pins which ads may be fetched again (#5154): those let go long enough ago, the
// longest gone first, unless the library holds the item in some other form or it is being fetched.
func testListRestedAds(t *testing.T, newStore NewStoreFunc) {
	f := newTurnoverFixture(t, newStore)
	ctx, ready, day := t.Context(), pipelinestate.DispositionReady, 24*time.Hour
	want := func(when string, before time.Time, want ...string) []acquisition.RestedAd {
		t.Helper()
		ads, err := f.ListRestedAds(ctx, before)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, ad := range ads {
			got = append(got, ad.RemoteID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: rested = %v, want %v", when, got, want)
		}
		return ads
	}
	want("an empty store", f.t0)

	late, early := f.add("late", "run-1", ready, 0), f.add("early", "run-1", ready, 0)
	f.fetched("a", "late", late, acquisition.ArtifactConsumed)
	f.fetched("b", "early", early, acquisition.ArtifactConsumed)
	f.fetched("c", "on-air", f.add("on air", "run-1", ready, 0), acquisition.ArtifactConsumed)
	f.fetched("d", "refused", f.add("refused", "run-1", pipelinestate.DispositionRejected, 0), acquisition.ArtifactConsumed)
	want("nothing let go", f.t0.Add(100*day))
	f.letGo(late, f.t0.Add(2*day))
	f.letGo(early, f.t0.Add(day))
	want("before any has rested", f.t0)
	want("with one rested", f.t0.Add(day), "early")

	// What it was fetched as and what was learned of it come back with it.
	c := clipAt("turnover/spot.mp4", "Spot", clips.PSA, 45_000)
	c.Era, c.Country, c.Language = 1987, "CA", "fr"
	if err := f.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: f.t0}); err != nil {
		t.Fatal(err)
	}
	f.row(c.Hash, "run-1", ready)
	f.fetched("e", "spot", c.Hash, acquisition.ArtifactConsumed)
	f.letGo(c.Hash, f.t0.Add(3*day))
	all := want("with all rested", f.t0.Add(3*day), "early", "late", "spot")
	spot := all[2]
	if spot.DownloadItem != (acquisition.DownloadItem{Kind: "archive", SourceID: "archive:classic", RemoteID: "spot",
		URL: "https://archive.org/details/spot", DurationMS: 45_000, Gap: "era:1994"}) || spot.Title != "Spot" {
		t.Errorf("rested ad = %+v, want the item as it was fetched", spot)
	}
	if facts := (listing.Facts{Role: clips.PSA, Era: pod.EraRange{From: 1987, To: 1987}, Country: "CA", Languages: [][]string{{"fr"}}}); spot.Facts.Role != facts.Role ||
		spot.Facts.Era != facts.Era || spot.Facts.Country != facts.Country || len(spot.Facts.Languages) != 1 || !slices.Equal(spot.Facts.Languages[0], []string{"fr"}) {
		t.Errorf("facts = %+v, want %+v", spot.Facts, facts)
	}

	// An item on its way again, and one that came in as other bytes that are on air.
	f.fetched("f", "early", "", acquisition.ArtifactPublished)
	f.fetched("g", "late", f.add("late, sharper", "run-1", ready, 0), acquisition.ArtifactConsumed)
	want("with two fetched since", f.t0.Add(3*day), "spot")

	// One no channel could air for a reason its listing would not show stays away, and so does one more
	// than its holiday needed, since no set counts a holiday clip. Nor does one count a network's own
	// piece, so the promo stays away though it was let go for its years.
	local, dated := f.add("local", "run-1", ready, 0), f.add("dated", "run-1", ready, 0)
	carol, bonfire := f.add("carol", "run-1", ready, 0), f.add("bonfire", "run-1", ready, 0)
	branded := clipAt("turnover/promo.mp4", "Promo", clips.Interstitial, 30_000)
	branded.Network = "Nine Lanterns"
	if err := f.UpsertClip(ctx, Clip{Clip: branded, UpdatedAt: f.t0}); err != nil {
		t.Fatal(err)
	}
	promo := branded.Hash
	f.row(promo, "run-1", ready)
	f.fetched("o", "promo", promo, acquisition.ArtifactConsumed)
	f.fetched("h", "local", local, acquisition.ArtifactConsumed)
	f.fetched("i", "dated", dated, acquisition.ArtifactConsumed)
	f.fetched("m", "carol", carol, acquisition.ArtifactConsumed)
	f.fetched("n", "bonfire", bonfire, acquisition.ArtifactConsumed)
	if _, err := f.MarkIdleClips(ctx, map[string]string{
		local: string(pod.FitGeography), dated: string(pod.FitEra), carol: string(pod.FitHoliday), bonfire: string(pod.FitSeason),
		promo: string(pod.FitEra),
	}, f.t0, day); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{local, dated, carol, bonfire, promo} {
		f.letGo(hash, f.t0)
	}
	want("with two that fitted no channel", f.t0.Add(3*day), "dated", "spot")

	// Its files are still to be moved, so a new download would go with them.
	owed := f.add("owed", "run-1", ready, 0)
	f.fetched("j", "owed", owed, acquisition.ArtifactConsumed)
	if retired, err := f.RetireReadyClip(ctx, owed, f.t0); err != nil || !retired {
		t.Fatalf("RetireReadyClip = %v, %v; want it retired", retired, err)
	}
	want("with files still to be moved", f.t0.Add(3*day), "dated", "spot")

	// The same item by another source is the same ad. It is offered by each, until one brings it as other
	// bytes, and it does not return once somebody has removed those.
	f.fetchedFrom("search:archive", "k", "spot", c.Hash, acquisition.ArtifactConsumed)
	if ads := want("with one two sources brought", f.t0.Add(3*day), "dated", "spot", "spot"); ads[1].Item() != ads[2].Item() || ads[1].Key() == ads[2].Key() {
		t.Errorf("offers = %+v and %+v, want one item by two sources", ads[1], ads[2])
	}
	f.fetchedFrom("search:archive", "l", "spot", f.add("spot, sharper", "run-1", ready, 0), acquisition.ArtifactConsumed)
	want("with it on air by the other source", f.t0.Add(3*day), "dated")
	if n, err := f.SetClipsRemoved(ctx, []string{"turnover/spot, sharper.mp4"}, f.t0); err != nil || n != 1 {
		t.Fatalf("SetClipsRemoved = %d, %v; want one", n, err)
	}
	want("with that one removed", f.t0.Add(3*day), "dated")

	// The clip that is let go was fetched as another item too, and that one is on air as other bytes.
	twice := f.add("twice", "run-1", ready, 0)
	f.fetched("m", "twice", twice, acquisition.ArtifactConsumed)
	f.fetched("n", "twice-again", twice, acquisition.ArtifactConsumed)
	f.letGo(twice, f.t0.Add(2*day))
	want("with one fetched as two items", f.t0.Add(3*day), "dated", "twice", "twice-again")
	f.fetched("o", "twice-again", "", acquisition.ArtifactPublished)
	want("with one of the two on its way", f.t0.Add(3*day), "dated")

	// One that has come back before, as other bytes, and been let go again is offered once.
	since := f.add("dated, since", "run-1", ready, 0)
	f.fetched("p", "dated", since, acquisition.ArtifactConsumed)
	want("with it back on air", f.t0.Add(3*day))
	f.letGo(since, f.t0.Add(2*day))
	want("with it let go again", f.t0.Add(3*day), "dated")

	// A channel that leaves an ad out names its bytes, which may come back as others. Either will do.
	channel := sampleChannel("leaves-one-out", 714, f.t0)
	for _, out := range []string{dated, since} {
		channel.Policy.Filler = &schedule.FillerSelection{Excluded: []string{out}}
		saved, err := f.SaveChannel(ctx, channel)
		if err != nil {
			t.Fatal(err)
		}
		channel = saved
		want("with one a channel leaves out", f.t0.Add(3*day))
	}
}

// testReturningClipWearsAfresh pins that an ad that comes back is worn by what it airs from then on, by
// each way its old airings reach it (#5154).
func testReturningClipWearsAfresh(t *testing.T, newStore NewStoreFunc) {
	ready := pipelinestate.DispositionReady
	play := func(f turnoverFixture, hash string, times int) {
		t.Helper()
		for i := range times {
			at := f.t0.Add(time.Duration(i+1) * 1000 * time.Hour)
			if _, err := f.RecordClipPlay(t.Context(), "channel-c", hash, at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, comeBack := range map[string]func(f turnoverFixture, gone string) string{
		"the same bytes": func(f turnoverFixture, gone string) string {
			if back, err := f.ReadmitClip(t.Context(), gone, "run-1", f.t0); err != nil || !back {
				t.Fatalf("ReadmitClip = %v, %v; want it back", back, err)
			}
			f.row(gone, "run-1", ready)
			f.compared(gone)
			return gone
		},
		"encoded to the same bytes": func(f turnoverFixture, gone string) string {
			original := f.add("original", "run-1", ready, 0)
			c, err := f.GetClip(t.Context(), original)
			if err != nil {
				t.Fatal(err)
			}
			c.Hash, c.Path = gone, "turnover/encoded.mp4"
			if err := f.ReplaceClipIdentity(t.Context(), original, c); err != nil {
				t.Fatal(err)
			}
			return gone
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTurnoverFixture(t, newStore)
			gone := f.add("gone", "run-1", ready, 7)
			f.want(5, []string{gone}, nil)
			f.letGo(gone, f.t0)
			back := comeBack(f, gone)
			f.want(5, nil, []string{back})
			play(f, back, 4)
			f.want(5, nil, []string{back})

			// The airings from before stay discounted when another copy takes its place.
			better := f.add("better", "run-1", ready, 0)
			f.merge(back, better, f.t0)
			f.want(5, nil, []string{better})
			if c, err := f.GetClip(t.Context(), better); err != nil || c.PlayCount != 11 {
				t.Fatalf("plays = %d, %v; want all 11 kept", c.PlayCount, err)
			}
			if _, err := f.RecordClipPlay(t.Context(), "channel-c", better, f.t0.Add(9000*time.Hour), f.t0.Add(9000*time.Hour)); err != nil {
				t.Fatal(err)
			}
			f.want(5, []string{better}, nil)
		})
	}
}
