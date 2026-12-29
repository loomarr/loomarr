package schedule

import (
	"github.com/loomarr/loomarr/internal/library/provision"
)

// resolveEntry turns one approved lineup entry into its desired slot(s). franchise carries
// the movie-franchise group tags (§5) computed across the eligible set; a movie whose Key is
// in it gets a PartGroup so its franchise stays together. Nil/absent ⇒ no franchise grouping.
//
// rp supplies the audience ceiling for the PER-EPISODE gate (§4): filterEntries can only judge
// a series entry by its summary rating, so the episode-level check has to happen here, where the
// episodes exist. report accumulates those drops; pass nil to run the gate without recording
// (the EligibleKeys pass does, so a drop is not counted twice).
func resolveEntry(e LineupEntry, avail Availability, policy PendingPolicy, franchise map[provision.Key]franchiseTag, rp ResolvedPolicy, report *ExclusionReport) []Slot {
	return resolveEntryWithTrace(e, avail, policy, franchise, rp, nil, nil, nil, report, nil)
}

// holidayMatches, when non-nil, collects which holidays each resolved episode of an ordinary
// (non-seasonal-titled) series is about, for holidayPlanner. A series whose own title is
// seasonal is already boosted and benched whole by applySeasonal, so it is not recorded.
func resolveEntryWithTrace(e LineupEntry, avail Availability, policy PendingPolicy, franchise map[provision.Key]franchiseTag, rp ResolvedPolicy, ruleScope *ScopePolicy, seasonalHolidays map[string]bool, holidayMatches map[string][]string, report *ExclusionReport, trace *scheduleTraceBuilder) []Slot {
	// A series expands into its episodes (each a program slot).
	if e.Key.IsSeries() {
		resolution := avail.ResolveEpisodes(e.Key)
		if eps := resolution.Programs; len(eps) > 0 {
			trace.add(ScheduleFact{Stage: StageAvailability, Outcome: OutcomeAvailable, Reason: ReasonAvailable, Key: e.Key, Title: e.Title})
			// Keep only the in-range episodes (in season/episode order), then tag multi-part
			// groups over that ordered set (§5) so consecutive-episode detection sees the
			// real neighbors. inRange preserves order, so parts stay contiguous for detection.
			//
			// ⚠ The audience gate runs HERE, before assignPartGroups, not after: dropping one
			// half of a two-parter from an already-tagged group would leave a PartGroup whose
			// missing member the deck still treats as atomic.
			inRange := eps[:0:0]
			scopeDropped := 0
			audienceDropped := 0
			for _, ep := range eps {
				if !e.inSeasonRange(ep.Season) { // outside the entry's season range → drop
					trace.add(episodeFact(e, ep, StageEpisodeSelection, OutcomeOmitted, ReasonOutOfSeasonRange))
					continue
				}
				// Airing dates are a playable-program constraint, not merely a series-entry
				// check. The Simpsons began in 1989 but a 1989–1999 Channel (or rule) must not
				// therefore admit a 2022 episode. Unknown episode years fail open: scope is
				// taste, not safety, and older persisted episode caches decode the year as zero.
				if ep.Year > 0 && (!rp.Scope.seriesAiringDateOK(ep.Year) || (ruleScope != nil && !ruleScope.seriesAiringDateOK(ep.Year))) {
					scopeDropped++
					trace.add(episodeFact(e, ep, StageHardFilter, OutcomeExcluded, ReasonOutOfScope))
					if report != nil {
						report.Items = append(report.Items, ExcludedItem{Key: e.Key, Title: episodeLabel(e, ep), Reason: "out_of_scope"})
					}
					continue
				}
				// §4 per-episode ceiling. A series entry reached this far because its SUMMARY
				// rating cleared the gate; an individual episode rated above the ceiling must
				// still not air (King of the Hill: a TV-PG show holding two TV-14 episodes).
				if rp.Ceiling != "" || rp.Unrated == UnratedExclude {
					switch episodeVerdict(ep.OfficialRating, e.OfficialRating, rp.Ceiling, rp.Unrated) {
					case verdictOverCeiling:
						audienceDropped++
						trace.add(episodeFact(e, ep, StageHardFilter, OutcomeExcluded, ReasonOverCeiling))
						if report != nil {
							report.OverCeiling++
							report.Items = append(report.Items, ExcludedItem{
								Key: e.Key, Title: episodeLabel(e, ep), Reason: "over_ceiling",
							})
						}
						continue
					case verdictUnratedExcluded:
						audienceDropped++
						trace.add(episodeFact(e, ep, StageHardFilter, OutcomeExcluded, ReasonUnrated))
						if report != nil {
							report.Unrated++
							report.Items = append(report.Items, ExcludedItem{
								Key: e.Key, Title: episodeLabel(e, ep), Reason: "unrated",
							})
						}
						continue
					}
				}
				inRange = append(inRange, ep)
			}
			assignPartGroups(string(e.Key), inRange)
			beforeSeasonal := len(inRange)
			inRange = filterExclusiveEpisodes(e, inRange, resolution.EditorialUnavailable, seasonalHolidays, rp.Calendar.Vocab(), report, trace)
			seasonalDropped := beforeSeasonal - len(inRange)
			beforeEditorial := len(inRange)
			inRange = selectEpisodesWithTrace(e, inRange, resolution.EditorialUnavailable, rp.Calendar.Vocab(), trace)
			editorialDropped := beforeEditorial - len(inRange)
			out := make([]Slot, 0, len(inRange))
			recordHolidays := holidayMatches != nil && !aboutAnyHoliday(e, rp.Calendar.Vocab())
			for _, ep := range inRange {
				if recordHolidays {
					if ids := episodeHolidays(ep, rp.Calendar.Vocab()); len(ids) > 0 {
						holidayMatches[ep.LibraryItemID] = ids
					}
				}
				out = append(out, Slot{
					Kind:          SlotProgram,
					Key:           e.Key,
					LibraryItemID: ep.LibraryItemID,
					Title:         ep.shownTitle(),
					DurationMs:    ep.DurationMs,
					PartGroup:     ep.PartGroup,
					PartIndex:     ep.PartIndex,
					Season:        ep.Season,
					Episode:       ep.Episode,
					// The ENTRY's title is the series name; the episode's is its own. Both are
					// needed downstream: XMLTV puts the series in `<title>` and the episode in
					// `<sub-title>`, and dropping the series here is what made every episode
					// appear in the guide as an unrelated programme.
					SeriesTitle: e.Title,
				})
			}
			if len(out) > 0 {
				return out
			}
			// ⚠ A series the AUDIENCE GATE emptied resolves to NOTHING, not a pending slot.
			// A pending slot means "approved, still acquiring" — it advertises the title as
			// coming, and under PodFill it holds airtime open for it. Neither is true of a
			// show whose every episode the ceiling refused: it is not late, it is excluded,
			// and promising it on a kids channel is the leak wearing a different hat.
			if audienceDropped > 0 {
				return nil
			}
			// Likewise, a series whose known episodes were all outside the era is
			// excluded, not advertised as still acquiring. An explicit season window
			// with no local match retains the existing pending behavior below.
			if scopeDropped > 0 || seasonalDropped > 0 || editorialDropped > 0 {
				return nil
			}
			// The range matched no in-library episodes yet → pending (like an
			// unavailable series), not an empty channel.
		}
		// Series with no playable (in-range) episodes yet → a single placeholder.
		trace.add(pendingAvailabilityFact(e, policy))
		return []Slot{pendingSlot(e, policy)}
	}

	// A movie (or any non-series) resolves to a single program slot.
	if itemID, durationMs, ok := avail.Resolve(e.Key); ok {
		trace.add(ScheduleFact{Stage: StageAvailability, Outcome: OutcomeAvailable, Reason: ReasonAvailable, Key: e.Key, Title: e.Title})
		if durationMs == 0 {
			durationMs = e.DurationMs // fall back to the entry's own duration
		}
		slot := Slot{
			Kind:          SlotProgram,
			Key:           e.Key,
			LibraryItemID: itemID,
			Title:         e.Title,
			DurationMs:    durationMs,
		}
		// A movie in a franchise group carries its collection PartGroup + release-order
		// index, so collapse/expand keeps the franchise together, in order (§5).
		if tag, ok := franchise[e.Key]; ok {
			slot.PartGroup, slot.PartIndex = tag.group, tag.index
		}
		return []Slot{slot}
	}
	trace.add(pendingAvailabilityFact(e, policy))
	return []Slot{pendingSlot(e, policy)}
}

func pendingAvailabilityFact(e LineupEntry, policy PendingPolicy) ScheduleFact {
	reason := ReasonUnavailablePodFill
	if policy == ComingSoon {
		reason = ReasonUnavailableComingSoon
	}
	return ScheduleFact{Stage: StageAvailability, Outcome: OutcomePending, Reason: reason, Key: e.Key, Title: e.Title}
}

func episodeFact(e LineupEntry, ep ResolvedProgram, stage ScheduleStage, outcome ScheduleOutcome, reason ScheduleReason) ScheduleFact {
	return ScheduleFact{Stage: stage, Outcome: outcome, Reason: reason, Key: e.Key,
		Title: episodeLabel(e, ep), Season: ep.Season, Episode: ep.Episode}
}
