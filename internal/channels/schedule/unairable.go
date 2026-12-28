package schedule

import (
	"slices"

	"github.com/loomarr/loomarr/internal/library/provision"
)

// ReconcileFindings is what the last reconcile found about a channel, as opposed to what anyone
// decided (programming-design §2.1): the relaxations it applied and the lineup titles that cannot
// air. Each reconcile recomputes it from scratch and saves it with the desired lineup, so it
// un-relaxes and empties by itself once the pool recovers. No client writes it. Stored as
// reconcile_findings_json on the channel row, beside policy_json.
type ReconcileFindings struct {
	// Applied records the relaxation-ladder steps the reconcile took (§7). Each separation guard
	// relaxes at most once, so a channel records at most four.
	Applied []AppliedRelaxation `json:"applied,omitempty" maxItems:"8"`
	// Unairable lists the lineup titles that put nothing into the cycle, each with why (#4140), in
	// lineup order.
	Unairable []UnairableTitle `json:"unairable,omitempty" maxItems:"512"`
	// Resting counts the lineup titles the active rule or the seasonal bench rests for now. They
	// air at their time, so none of them is unairable.
	Resting int `json:"resting,omitempty" minimum:"0" doc:"How many lineup titles rest for now, out of season or outside the active rule"`
}

// Findings is what this computation found, as the reconcile records it on the channel.
func (d DesiredLineup) Findings() ReconcileFindings {
	return ReconcileFindings{Applied: d.Applied, Unairable: d.Unairable, Resting: d.Resting}
}

// SameTitles reports whether two reconciles found the same of the lineup's titles, so a reader of
// one needs no word of the other.
func (f ReconcileFindings) SameTitles(o ReconcileFindings) bool {
	return f.Resting == o.Resting && slices.Equal(f.Unairable, o.Unairable)
}

// WithLostFiles is the findings with each title that is missing from the library although it was
// downloaded recorded as UnairableFileNotFound. downloaded says whether a title was.
func (f ReconcileFindings) WithLostFiles(downloaded func(provision.Key) bool) ReconcileFindings {
	f.Unairable = slices.Clone(f.Unairable)
	for i, t := range f.Unairable {
		if t.Reason == UnairableNotInLibrary && downloaded(t.Key) {
			f.Unairable[i].Reason = UnairableFileNotFound
		}
	}
	return f
}

// UnairableTitle is one lineup title that contributes nothing to the channel's cycle, with why
// (#4140 step 1). It answers "why has this never aired" on the channel page. A title the active
// rule or the seasonal bench rests is not here: it airs at its time.
type UnairableTitle struct {
	Key    provision.Key   `json:"key"`
	Title  string          `json:"title"`
	Reason UnairableReason `json:"reason" enum:"not_in_library,file_not_found,no_episodes_in_seasons,over_ceiling,unrated,out_of_scope,no_episodes_selected"`
}

// UnairableReason is why a lineup title cannot air.
type UnairableReason string

const (
	// UnairableNotInLibrary: the title was never downloaded, so the library holds no file for it.
	UnairableNotInLibrary UnairableReason = "not_in_library"
	// UnairableFileNotFound: the title is downloaded, but the library holds no file for it (#3357):
	// its folder isn't one Loomarr reads, or the scan hasn't found it yet. The scheduler sees only
	// that nothing resolves, so the reconcile, which reads the title's record, tells it apart from
	// UnairableNotInLibrary (WithLostFiles).
	UnairableFileNotFound UnairableReason = "file_not_found"
	// UnairableNoEpisodesInSeasons: the library holds episodes, but none in the seasons the
	// lineup asks for.
	UnairableNoEpisodesInSeasons UnairableReason = "no_episodes_in_seasons"
	// UnairableOverCeiling: the title, or every episode of it, is rated above the audience ceiling.
	UnairableOverCeiling UnairableReason = "over_ceiling"
	// UnairableUnrated: the title has no rating and the channel's ceiling refuses unrated titles.
	UnairableUnrated UnairableReason = "unrated"
	// UnairableOutOfScope: the title, or every episode of it, falls outside the channel's dates,
	// genres or runtime.
	UnairableOutOfScope UnairableReason = "out_of_scope"
	// UnairableNoEpisodesSelected: the lineup's episode selection left nothing to air.
	UnairableNoEpisodesSelected UnairableReason = "no_episodes_selected"
)

// unairableTitles reports, in lineup order, each entry that put no programme into the cycle.
//
//   - entries is the approved lineup; channelEligible is what the audience and scope filters let
//     through, and rested what the active rule or the seasonal bench took out of that for now;
//   - resolved maps each resolved entry to the slots it resolved to;
//   - report is the exclusion report, which names the filter that refused a title or its episodes.
func unairableTitles(entries, channelEligible []LineupEntry, rested map[provision.Key]bool, resolved map[provision.Key][]Slot, report ExclusionReport, avail Availability) []UnairableTitle {
	passed := make(map[provision.Key]bool, len(channelEligible))
	for _, e := range channelEligible {
		passed[e.Key] = true
	}
	refused := map[provision.Key]string{}
	for _, it := range report.Items {
		if _, ok := refused[it.Key]; !ok {
			refused[it.Key] = it.Reason
		}
	}
	var out []UnairableTitle
	for _, e := range entries {
		if rested[e.Key] {
			continue
		}
		var reason UnairableReason
		switch slots, ok := resolved[e.Key]; {
		case !passed[e.Key]:
			reason = filterReason(refused[e.Key])
			// A title's rating is read from the library, so one the library lacks is unrated because
			// it is missing: the limits aren't what keeps it off.
			if reason == UnairableUnrated && !inLibrary(avail, e.Key) {
				reason = UnairableNotInLibrary
			}
		case !ok:
			continue // not resolved this computation (the rule's scope took it out): it airs at its time
		case hasProgram(slots):
			continue
		case len(slots) > 0: // a placeholder: nothing the lineup asks for is in the library
			reason = UnairableNotInLibrary
			if e.Key.IsSeries() && inLibrary(avail, e.Key) {
				reason = UnairableNoEpisodesInSeasons
			}
		default: // resolved to nothing: the filters refused every episode, or the selection did
			reason = UnairableNoEpisodesSelected
			if r, ok := refused[e.Key]; ok {
				reason = filterReason(r)
			}
		}
		out = append(out, UnairableTitle{Key: e.Key, Title: e.Title, Reason: reason})
	}
	return out
}

// inLibrary reports whether the library holds the film, or any episode of the series.
func inLibrary(avail Availability, key provision.Key) bool {
	if key.IsSeries() {
		return len(avail.ResolveEpisodes(key).Programs) > 0
	}
	_, _, ok := avail.Resolve(key)
	return ok
}

func hasProgram(slots []Slot) bool {
	for _, s := range slots {
		if s.IsProgram() {
			return true
		}
	}
	return false
}

// filterReason maps an exclusion-report reason onto the reason a title cannot air.
func filterReason(r string) UnairableReason {
	switch r {
	case "over_ceiling":
		return UnairableOverCeiling
	case "unrated":
		return UnairableUnrated
	default:
		return UnairableOutOfScope
	}
}
