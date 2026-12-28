package pod

import (
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
)

// Freshness is how fast the household wants its ads to change (`filler.freshness`, decision 25 of
// #3838).
type Freshness string

const (
	FreshnessSlow   Freshness = "slow"
	FreshnessNormal Freshness = "normal"
	FreshnessFast   Freshness = "fast"
)

// WearsAfter is how much of an ad the household has before it is worn and makes way for a fresh one
// (#5154). The time on a Tunarr channel's list is in proportion to the airings.
func (f Freshness) WearsAfter() clips.Wear {
	const day = 24 * time.Hour
	switch f {
	case FreshnessSlow:
		return clips.Wear{Airings: 10, Listed: 56 * day}
	case FreshnessFast:
		return clips.Wear{Airings: 3, Listed: 17 * day}
	default:
		return clips.Wear{Airings: 5, Listed: 28 * day}
	}
}

// ReturnsAfter is how long an ad that was let go stays away before it may be fetched again, twice as
// long on slow as on normal, as WearsAfter is.
func (f Freshness) ReturnsAfter() time.Duration {
	const month = 30 * 24 * time.Hour
	switch f {
	case FreshnessSlow:
		return 12 * month
	case FreshnessFast:
		return 4 * month
	default:
		return 6 * month
	}
}

// WearsAfter is what wears a clip out, zero when nothing does.
func (a *Adapter) WearsAfter() clips.Wear { return a.pol().WearsAfter }
