package app

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/operator"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/routine"
	"github.com/loomarr/loomarr/internal/platform/settings"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/testkit"
)

type automaticSetting bool

func (a automaticSetting) Value(key string) any {
	if key == settings.FillerSourceAutomatic.Key() {
		return bool(a)
	}
	return nil
}

type noClips struct{}

func (noClips) AllClips(context.Context) ([]pod.Clip, error) { return nil, nil }

// Decision 0053: Loomarr switches on the shipped sources that suit the channels only while the
// household lets it choose. Turning that off switches off every one it had on.
func TestSuitedSourcesFollowTheHouseholdsSwitch(t *testing.T) {
	ctx := t.Context()
	st := testkit.MigratedSQLiteStore(t)
	list, err := filler.CuratedSources()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.OfferCuratedSources(ctx, list, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveChannel(ctx, channelstore.Channel{
		Channel: schedule.Channel{ID: "ch1", Name: "Fifties", Number: 5, Strategy: schedule.Shuffle, Status: schedule.StatusLive},
		Policy:  schedule.ChannelPolicy{Filler: &schedule.FillerSelection{Era: &schedule.Range{From: 1950, To: 1959}}},
	}); err != nil {
		t.Fatal(err)
	}
	policy := func() pod.Policy { return pod.Policy{Geography: pod.Geography{Country: "US"}} }
	log := slog.New(slog.DiscardHandler)
	preview := operator.NewPodPreview(st, pod.NewAdapter(noClips{}, nil, policy, log))
	enabledAfterPass := func(automatic bool) map[string]bool {
		t.Helper()
		routine.NewCuratedSources(st, policy, suitedSources(automaticSetting(automatic), st, preview), log).Run(ctx)
		sources, err := st.ListFillerSources(ctx)
		if err != nil {
			t.Fatal(err)
		}
		on := map[string]bool{}
		for _, s := range sources {
			on[s.ID] = s.Enabled
		}
		return on
	}

	before := enabledAfterPass(false)
	chosen := enabledAfterPass(true)
	for _, s := range list.Sources {
		fifties := s.EraFrom == 0 || s.EraFrom <= 1959
		suits := fifties && (s.Country == "" || s.Country == "US")
		if want := before[s.SourceID()] || suits; chosen[s.SourceID()] != want {
			t.Errorf("%s on = %v while Loomarr chooses, want %v", s.Label, chosen[s.SourceID()], want)
		}
	}
	const agency = "archive:adviews" // the one shipped source of the fifties
	if before[agency] || !chosen[agency] {
		t.Errorf("%s on = %v before and %v while Loomarr chooses, want it switched on by the setting", agency, before[agency], chosen[agency])
	}
	// A source the operator marks as another country's is not fetched for this household, so it goes off.
	if err := st.SetFillerSourceGeography(ctx, agency, pod.Geography{Country: "GB"}); err != nil {
		t.Fatal(err)
	}
	if enabledAfterPass(true)[agency] {
		t.Errorf("%s stays on though the operator marked it British", agency)
	}
	for id, on := range enabledAfterPass(false) {
		if on != before[id] {
			t.Errorf("%s on = %v after the setting went off, want %v as before", id, on, before[id])
		}
	}
}
