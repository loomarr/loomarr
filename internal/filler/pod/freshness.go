package pod

import "time"

// Freshness is how fast the household wants its ads to change (`filler.freshness`, decision 25 of
// #3838).
type Freshness string

const (
	FreshnessSlow   Freshness = "slow"
	FreshnessNormal Freshness = "normal"
	FreshnessFast   Freshness = "fast"
)

// WearsAfter is how many times the household watches an ad before it is worn and makes way for a fresh
// one (#5154).
func (f Freshness) WearsAfter() int {
	switch f {
	case FreshnessSlow:
		return 10
	case FreshnessFast:
		return 3
	default:
		return 5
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

// WearsAfter is the watched airings after which a clip is worn, 0 when none ever is.
func (a *Adapter) WearsAfter() int { return a.pol().WearsAfter }
