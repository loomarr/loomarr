package pod

import "time"

// Year is a single-year era, the shape most pod tests set.
func Year(y int) EraRange { return EraRange{From: y, To: y} }

// SizePool is sizePool for channels known only by their era windows, no lineup years.
func SizePool(airings []Airing, windows map[string][]EraRange, spacing time.Duration, now time.Time) poolTargets {
	splits := make(map[string]decadeSplit, len(windows))
	for channel, w := range windows {
		splits[channel] = splitDecades(w, nil, now.Year())
	}
	return sizePool(airings, splits, spacing, now)
}

// For is what a channel with these windows and no known lineup years needs from all its decades.
func (t poolTargets) For(windows []EraRange, thisYear int) int {
	total := 0
	for _, n := range t.perDecade(splitDecades(windows, nil, thisYear)) {
		total += n
	}
	return total
}
