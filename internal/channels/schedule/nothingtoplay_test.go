package schedule

import "testing"

func TestWhyNothingToPlay(t *testing.T) {
	unairable := func(reasons ...UnairableReason) ReconcileFindings {
		var f ReconcileFindings
		for _, r := range reasons {
			f.Unairable = append(f.Unairable, UnairableTitle{Reason: r})
		}
		return f
	}
	placeholder := []Slot{{Kind: SlotFiller, Key: "movie:tmdb:90000001"}}

	tests := []struct {
		name     string
		status   ChannelStatus
		desired  []Slot
		findings ReconcileFindings
		want     *NothingToPlay
	}{
		{
			name: "files not found is said before the rest", status: StatusEmpty, desired: placeholder,
			findings: unairable(UnairableNotInLibrary, UnairableOverCeiling, UnairableFileNotFound, UnairableFileNotFound),
			want:     &NothingToPlay{Reason: NothingToPlayFilesNotFound, Titles: 2},
		},
		{
			name: "missing downloads are said before the limits", status: StatusEmpty, desired: placeholder,
			findings: unairable(UnairableUnrated, UnairableNotInLibrary, UnairableNoEpisodesInSeasons),
			want:     &NothingToPlay{Reason: NothingToPlayNotDownloaded, Titles: 2},
		},
		{
			name: "every limit is one reason", status: StatusEmpty,
			findings: unairable(UnairableOverCeiling, UnairableUnrated, UnairableOutOfScope, UnairableNoEpisodesSelected),
			want:     &NothingToPlay{Reason: NothingToPlayRuledOut, Titles: 4},
		},
		{
			name: "a drifted channel that lost everything", status: StatusDrifted, desired: placeholder,
			findings: unairable(UnairableFileNotFound),
			want:     &NothingToPlay{Reason: NothingToPlayFilesNotFound, Titles: 1},
		},
		{
			name: "a channel with a programme", status: StatusLive, desired: []Slot{{Kind: SlotProgram, LibraryItemID: "film-1"}},
			findings: unairable(UnairableFileNotFound),
		},
		{name: "a paused channel", status: StatusPaused, findings: unairable(UnairableFileNotFound)},
		{name: "a detached channel", status: StatusDetached, findings: unairable(UnairableFileNotFound)},
		{name: "a channel being built", status: StatusBuilding, findings: unairable(UnairableFileNotFound)},
		{
			name: "titles that only rest", status: StatusEmpty, findings: ReconcileFindings{Resting: 3},
			want: &NothingToPlay{Reason: NothingToPlayResting, Titles: 3},
		},
		{
			name: "the limits don't leave out everything while a title rests", status: StatusEmpty,
			findings: ReconcileFindings{Resting: 2, Unairable: unairable(UnairableOverCeiling).Unairable},
			want:     &NothingToPlay{Reason: NothingToPlayResting, Titles: 2},
		},
		{
			name: "a missing file is said before what rests", status: StatusEmpty,
			findings: ReconcileFindings{Resting: 2, Unairable: unairable(UnairableFileNotFound).Unairable},
			want:     &NothingToPlay{Reason: NothingToPlayFilesNotFound, Titles: 1},
		},
		{name: "an empty lineup", status: StatusEmpty},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := WhyNothingToPlay(tt.status, tt.desired, tt.findings)
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
