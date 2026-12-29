package schedule

// NothingToPlay is why a channel has no programme at all, for the screens a person meets it on
// (#3357): one reason and how many of its titles it holds for. The channel's own page lists each
// title's reason (ReconcileFindings.Unairable).
type NothingToPlay struct {
	Reason NothingToPlayReason `json:"reason" enum:"files_not_found,not_downloaded,resting,ruled_out" doc:"files_not_found: titles are downloaded, but Loomarr has found no file for them; not_downloaded: the library doesn't hold what the lineup asks for yet; resting: titles are out of season or outside the active rule, and come back at their time; ruled_out: the channel's own limits leave out everything it has"`
	Titles int                 `json:"titles" minimum:"1" doc:"How many of the channel's titles the reason holds for"`
}

// NothingToPlayReason is the one reason said for a whole channel.
type NothingToPlayReason string

const (
	// NothingToPlayFilesNotFound: titles are downloaded, but the Library holds no file for them.
	// The media folders are what to look at.
	NothingToPlayFilesNotFound NothingToPlayReason = "files_not_found"
	// NothingToPlayNotDownloaded: the library does not hold what the lineup asks for yet.
	NothingToPlayNotDownloaded NothingToPlayReason = "not_downloaded"
	// NothingToPlayResting: titles are out of season or outside the active rule, so the channel comes
	// back by itself at their time.
	NothingToPlayResting NothingToPlayReason = "resting"
	// NothingToPlayRuledOut: the channel's limits or its episode choice leave out everything it has.
	NothingToPlayRuledOut NothingToPlayReason = "ruled_out"
)

// WhyNothingToPlay is the reason a channel has nothing to play, from what its last reconcile saved,
// or nil when it has a programme or its lineup is empty. A paused or detached channel is off on
// purpose, and one being built has no answer yet, so neither gives a reason.
//
// Titles can be off for different reasons at once. A missing file is said first, since a person can
// act on it, then a missing download. The channel's limits come last: while any title only rests,
// they don't leave out everything.
func WhyNothingToPlay(status ChannelStatus, desired []Slot, findings ReconcileFindings) *NothingToPlay {
	if !status.Reconcilable() || status == StatusBuilding || hasProgram(desired) {
		return nil
	}
	counts := map[NothingToPlayReason]int{NothingToPlayResting: findings.Resting}
	for _, t := range findings.Unairable {
		counts[channelReason(t.Reason)]++
	}
	for _, reason := range []NothingToPlayReason{
		NothingToPlayFilesNotFound, NothingToPlayNotDownloaded, NothingToPlayResting, NothingToPlayRuledOut,
	} {
		if n := counts[reason]; n > 0 {
			return &NothingToPlay{Reason: reason, Titles: n}
		}
	}
	return nil
}

func channelReason(r UnairableReason) NothingToPlayReason {
	switch r {
	case UnairableFileNotFound:
		return NothingToPlayFilesNotFound
	case UnairableNotInLibrary, UnairableNoEpisodesInSeasons:
		return NothingToPlayNotDownloaded
	default:
		return NothingToPlayRuledOut
	}
}
