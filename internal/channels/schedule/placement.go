package schedule

import "github.com/loomarr/loomarr/internal/library/provision"

// placement is an arrangement being built: which programmes are placed, in what order, and the
// running totals that say whether a series may air next.
//
// Whether a programme fits depends only on its series: how long that series has just run, and how
// much has aired since it was last on. Both are kept per series, so asking costs a lookup, not a
// walk back over what is placed. The search asks for every series at every position of every deal,
// which is most of what a cycle costs to compute (#4428).
type placement struct {
	programs []Slot
	show     []int // each programme's series, numbered in order of first appearance
	keyless  int   // the series number of the empty key, or -1

	blockMax int
	gapMs    int64

	used  []bool
	left  []int // programmes still to place, per series
	total int   // programmes still to place

	// next and prev link each series' programmes still to place, in the incoming order, as a ring
	// through len(programs)+series. A placed programme keeps its own links, so unplacing in reverse
	// order puts it back where it was.
	next, prev []int

	placed []int   // programme indexes, in play order
	run    []int   // per position: how many in a row of its series end there
	since  []int   // per position: the position its series aired at before, or -1
	end    []int64 // per position: runtime up to and including it
	last   []int   // per series: its latest position, or -1

	tiers []tier // scratch for rank, per series
}

// tier is how good a choice a series is for the next position; lower is better.
type tier int

const (
	switches  tier = iota // fits, and changes series
	continues             // fits, and carries on the series that is on
	misfit                // breaks a separation rule
)

func newPlacement(programs []Slot, rp ResolvedPolicy) *placement {
	n := len(programs)
	p := &placement{
		programs: programs,
		show:     make([]int, n),
		keyless:  -1,
		blockMax: rp.Sep.BlockMax,
		gapMs:    rp.Sep.SeriesMinGap.Milliseconds(),
		used:     make([]bool, n),
		total:    n,
		placed:   make([]int, 0, n),
		run:      make([]int, 0, n),
		since:    make([]int, 0, n),
		end:      make([]int64, 0, n),
	}
	numbers := map[provision.Key]int{}
	for i, s := range programs {
		key := seriesKeyOf(s)
		number, ok := numbers[key]
		if !ok {
			number = len(numbers)
			numbers[key] = number
			p.left = append(p.left, 0)
			p.last = append(p.last, -1)
			if key == "" {
				p.keyless = number
			}
		}
		p.show[i] = number
		p.left[number]++
	}
	p.tiers = make([]tier, len(numbers))
	p.next, p.prev = make([]int, n+len(numbers)), make([]int, n+len(numbers))
	for show := range p.left {
		p.next[n+show], p.prev[n+show] = n+show, n+show
	}
	for i, show := range p.show {
		end := n + show
		tail := p.prev[end]
		p.next[tail], p.prev[i], p.next[i], p.prev[end] = i, tail, end, i
	}
	return p
}

// place airs programme i next.
func (p *placement) place(i int) {
	show, at := p.show[i], len(p.placed)
	run, before := 1, int64(0)
	if at > 0 {
		before = p.end[at-1]
		if p.last[show] == at-1 {
			run = p.run[at-1] + 1
		}
	}
	p.placed = append(p.placed, i)
	p.run = append(p.run, run)
	p.since = append(p.since, p.last[show])
	p.end = append(p.end, before+p.programs[i].DurationMs)
	p.last[show] = at
	p.used[i] = true
	p.next[p.prev[i]], p.prev[p.next[i]] = p.next[i], p.prev[i]
	p.left[show]--
	p.total--
}

// unplace takes the latest programme back off.
func (p *placement) unplace() {
	at := len(p.placed) - 1
	i := p.placed[at]
	show := p.show[i]
	p.last[show] = p.since[at]
	p.placed, p.run, p.since, p.end = p.placed[:at], p.run[:at], p.since[:at], p.end[:at]
	p.used[i] = false
	p.next[p.prev[i]], p.prev[p.next[i]] = i, i
	p.left[show]++
	p.total++
}

// fits reports whether a programme of the series may air next: its run stays within blockMax, and
// at least the series gap has aired since it was last on (§3).
func (p *placement) fits(show int) bool {
	last, at := p.last[show], len(p.placed)
	if last < 0 {
		return true
	}
	if p.blockMax > 0 && last == at-1 && p.run[last] >= p.blockMax {
		return false
	}
	return p.gapMs <= 0 || p.end[at-1]-p.end[last] >= p.gapMs
}

// rank fills tiers for the next position. With crowding, a series that must carry on its run for
// the rest to fit ranks as well as one that changes series (see crowded).
func (p *placement) rank(crowding bool) {
	prev := p.keyless
	if at := len(p.placed); at > 0 {
		prev = p.show[p.placed[at-1]]
	}
	for show, left := range p.left {
		switch {
		case left == 0 || !p.fits(show):
			p.tiers[show] = misfit
		case show != prev || crowding && p.crowded(left):
			p.tiers[show] = switches
		default:
			p.tiers[show] = continues
		}
	}
}

// crowded reports whether a series with `left` of the remaining slots must continue its run for
// the rest to fit: on a loop, runs of at most blockMax split by the others' slots hold at most
// blockMax per other slot, so a series at that limit would otherwise end in one long run.
// Alternating is the better choice everywhere else; here it spends the slots that split the
// series' runs (twenty episodes among five others aired five alternations, then fifteen in a
// row). At the limit rather than past it, so the last run leaves room for the first across the
// loop seam.
func (p *placement) crowded(left int) bool {
	return p.blockMax > 0 && left >= p.blockMax*(p.total-left)
}

// choice is a programme for the next position and what ranks it. Choices go by the lowest tier, then
// the series with the most left (spend the frequent series down first), then the incoming order.
type choice struct {
	programme int
	tier      tier
	left      int // programmes its series has left, itself included
}

// first is the programme to try first at the next position. Its tier is misfit when none fits. At
// least one programme must be left.
func (p *placement) first(crowding bool) choice {
	p.rank(crowding)
	return p.leading(choice{tier: -1})
}

// after is the programme to try once c, a choice for this position made with crowding, has been
// taken back off. ok is false when no other programme fits.
func (p *placement) after(c choice) (next choice, ok bool) {
	p.rank(true)
	for i := c.programme + 1; i < len(p.show); i++ {
		if show := p.show[i]; !p.used[i] && p.tiers[show] == c.tier && p.left[show] == c.left {
			return choice{i, c.tier, c.left}, true
		}
	}
	next = p.leading(c)
	return next, next.tier < misfit
}

// leading is the first choice among the series that rank strictly below c, or a misfit with none.
func (p *placement) leading(c choice) choice {
	best := choice{programme: -1, tier: misfit}
	for show, left := range p.left {
		t := p.tiers[show]
		if left == 0 || t < c.tier || t == c.tier && left >= c.left {
			continue
		}
		i := p.next[len(p.show)+show]
		if t < best.tier || t == best.tier && (left > best.left || left == best.left && i < best.programme) {
			best = choice{i, t, left}
		}
	}
	return best
}

// misfits is how many of the programmes left do not fit the next position.
func (p *placement) misfits() int {
	p.rank(true)
	n := 0
	for show, left := range p.left {
		if p.tiers[show] == misfit {
			n += left
		}
	}
	return n
}

// loops reports whether a full arrangement also keeps the rules where it wraps, last programme to
// first. The rules hold everywhere else, because nothing that breaks them is placed.
func (p *placement) loops() bool {
	n := len(p.placed)
	if n <= 1 {
		return true
	}
	first := p.show[p.placed[0]]
	if p.blockMax > 0 && first == p.show[p.placed[n-1]] {
		lead := 1
		for lead < n && p.show[p.placed[lead]] == first {
			lead++
		}
		if p.run[n-1]+lead > p.blockMax {
			return false
		}
	}
	if p.gapMs <= 0 {
		return true
	}
	for at, before := range p.since {
		if before >= 0 {
			continue // not the series' first airing in the loop
		}
		start := int64(0)
		if at > 0 {
			start = p.end[at-1]
		}
		// The series' gap across the wrap; one that airs once has no other airing to rest from.
		if last := p.last[p.show[p.placed[at]]]; last != at && p.end[n-1]-p.end[last]+start < p.gapMs {
			return false
		}
	}
	return true
}

// slots is the arrangement so far.
func (p *placement) slots() []Slot {
	out := make([]Slot, len(p.placed))
	for at, i := range p.placed {
		out[at] = p.programs[i]
	}
	return out
}
