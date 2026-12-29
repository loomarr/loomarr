package fillerroom

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels"
	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/fetch"
	"github.com/loomarr/loomarr/internal/filler/operator"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/quarantine"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/filler/storeadapter"
	"github.com/loomarr/loomarr/internal/filler/upkeep"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/playout/timeline"
	"github.com/loomarr/loomarr/internal/playout/tunarr"
	"github.com/loomarr/loomarr/internal/playout/tunarr/tunarrtest"
	"github.com/loomarr/loomarr/internal/testkit"
)

const (
	// monthTick is how often the simulated household's jobs run: a source is due every six hours.
	monthTick = 6 * time.Hour
	// monthClipBytes is what one simulated clip takes. Its file is sparse, so it takes no real room.
	monthClipBytes = 20 << 20
	// monthSpacing is how long an ad rests before it may air again.
	monthSpacing = 90 * time.Minute
	// monthBreakEvery and monthBreak are the breaks of every channel.
	monthBreakEvery = 15 * time.Minute
	monthBreak      = 2 * time.Minute
)

// monthItem is one item a simulated source lists, and what its clip turns out to be. The listing
// states a year and what the item is, as real ones do; the brand and category are only learned from
// the clip.
type monthItem struct {
	source.Item
	role     clips.Role
	era      int
	brand    string
	category string
	unusable bool // the pipeline refuses it
	copied   bool // it is one more copy of an ad the library holds
}

// monthProvider lists its sources in order, offering what the caller does not have.
type monthProvider struct{ items map[string][]*monthItem }

func (monthProvider) ID() source.ID { return "archive" }

func (monthProvider) Describe() source.Description { return source.Description{Fetched: true} }

func (p monthProvider) List(_ context.Context, src source.Source, req source.ListRequest) (source.Listing, error) {
	out := source.Listing{Checkpoint: src.Checkpoint, ReplaceOutcomes: true, Outcomes: source.Outcomes{}}
	fresh := 0
	for _, item := range p.items[src.ID] {
		if fresh >= max(req.List, 100) {
			break
		}
		if req.Known(item.Item) {
			continue
		}
		fresh++
		out.Items = append(out.Items, item.Item)
	}
	return out, nil
}

// monthTimeline airs a break on every channel each quarter of an hour.
type monthTimeline struct{}

func (monthTimeline) BroadcastsWithPending(_ context.Context, _ string, from, to time.Time) ([]timeline.Broadcast, error) {
	var out []timeline.Broadcast
	for at := from.Truncate(monthBreakEvery); at.Before(to); at = at.Add(monthBreakEvery) {
		out = append(out, timeline.Broadcast{Kind: schedule.SlotFiller, Start: at, Stop: at.Add(monthBreak)})
	}
	return out, nil
}

// monthAirings is the household's airings, each counted from the moment it is recorded.
type monthAirings struct{ st records.Combined }

func (a monthAirings) FillerAirings(ctx context.Context) (pod.AiringHistory, error) {
	airings, err := a.st.FillerAirings(ctx)
	return pod.AiringHistory{Airings: airings}, err
}

// month is a simulated household: real fetching, upkeep, ad sets and storage accounting over a real
// store, with invented sources, files that take no room, and a clock the test moves.
type month struct {
	t         *testing.T
	st        records.Combined
	dir       string
	now       time.Time
	budget    int64
	channels  []string
	items     map[string]*monthItem // by remote id
	pods      *pod.Adapter
	preview   operator.PodPreview
	fetcher   *acquisition.Fetcher
	governor  *storagegovernor.Governor
	preparing []preparingClip // what the pipeline finishes at the next tick
	// uncompared is what has gone on air since the identity job last ran, and copies how many it merged.
	uncompared []preparingClip
	copies     int
	downloads  map[string]int
	refused    int
	runs       int
	evenings   int
	// wearsAfter is what wears an ad out: more airings than any ad has here, unless a test sets it. The
	// app always has a limit too, and with none no arrival is ever seen to take a place in a set.
	wearsAfter clips.Wear
	// tunarr plays every channel when it is set. Nobody's viewing is seen then, and listed is how long
	// each clip has been on some channel's list.
	tunarr *tunarrtest.Tunarr
	listed map[string]time.Duration
	// rest is how long an ad that was let go stays away, and returned how often each clip that came back
	// had aired by then.
	rest     time.Duration
	returned map[string]int64
	// catalogLimit is filler.fetch.max_catalog_clips, 0 for none.
	catalogLimit int
	// fetchingOff is whether nothing is fetched, as when every source is switched off.
	fetchingOff bool
}

func newMonth(t *testing.T, budget int64, supply int, eras ...[2]int) *month {
	t.Helper()
	ctx := t.Context()
	m := &month{
		t: t, st: testkit.MigratedSQLiteStore(t), dir: t.TempDir(), budget: budget,
		now:   time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC),
		items: map[string]*monthItem{}, downloads: map[string]int{},
		rest: pod.FreshnessNormal.ReturnsAfter(), returned: map[string]int64{}, listed: map[string]time.Duration{},
		wearsAfter: clips.Wear{Airings: 1_000_000},
	}
	log := slog.New(slog.DiscardHandler)
	clock := func() time.Time { return m.now }
	policy := func() pod.Policy {
		return pod.Policy{Geography: pod.Geography{Country: "US"}, Cooldown: monthSpacing, PodMax: 4, WearsAfter: m.wearsAfter}
	}
	for i, era := range eras {
		m.channels = append(m.channels, fmt.Sprintf("ch-%d", i+1))
		m.setChannel(i, era)
	}
	provider := monthProvider{items: map[string][]*monthItem{}}
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range 3 {
		id := fmt.Sprintf("archive:reel-%d", i+1)
		testkit.SaveFillerSources(t, m.st, id)
		if err := m.st.SetFillerSourceGeography(ctx, id, pod.Geography{Country: "US"}); err != nil {
			t.Fatal(err)
		}
		for n := range supply {
			item := inventItem(rng, fmt.Sprintf("reel-%d-item-%04d", i+1, n))
			provider.items[id] = append(provider.items[id], item)
			m.items[item.ID] = item
		}
	}
	registry, err := source.NewRegistry(provider)
	if err != nil {
		t.Fatal(err)
	}
	m.pods = pod.NewAdapter(storeadapter.NewCatalog(m.st), monthAirings{m.st}, policy, log).WithClock(clock).WithTurnover(operator.NewTurnover(m.st))
	m.preview = operator.NewPodPreview(m.st, m.pods)
	m.fetcher = acquisition.NewFetcher(
		storeadapter.NewFetch(m.st, func() time.Duration { return monthTick }, func() pod.Geography { return policy().Geography }),
		registry, m, acquisition.FetchLimits{
			MaxPerRun: func() int { return 10 }, MaxCatalogClips: func() int { return m.catalogLimit },
		}, log,
	).WithClock(clock).WithCoverageGaps(m.gaps).WithDownloads(m.st).
		WithReturns(m.st.ListRestedAds, func() time.Duration { return m.rest })
	return m
}

// setChannel saves the household's i-th channel with the years its breaks draw from.
func (m *month) setChannel(i int, era [2]int) {
	m.t.Helper()
	id := m.channels[i]
	ch := channelstore.Channel{
		Channel: schedule.Channel{ID: id, Name: id, Number: i + 1, Strategy: schedule.Shuffle, Status: schedule.StatusLive},
	}
	if saved, err := m.st.GetChannel(m.t.Context(), id); err == nil {
		ch = saved
	}
	ch.Policy.Filler = &schedule.FillerSelection{Era: &schedule.Range{From: era[0], To: era[1]}}
	if _, err := m.st.SaveChannel(m.t.Context(), ch); err != nil {
		m.t.Fatal(err)
	}
}

var (
	monthBrands     = []string{"Zephyr", "Quillon", "Brightfield", "Marlowe", "Oakhaven", "Tindle", "Vexley", "Pomfrey", "Larkspur", "Dunmore"}
	monthCategories = []string{"soda", "cereal", "toys", "cars", "apparel", "retail", "games", "condiments"}
)

func inventItem(rng *rand.Rand, id string) *monthItem {
	item := &monthItem{era: 1970 + rng.IntN(40), role: clips.Commercial, unusable: rng.IntN(5) == 0}
	item.brand = fmt.Sprintf("%s %d", monthBrands[rng.IntN(len(monthBrands))], rng.IntN(20))
	title := fmt.Sprintf("%s commercial (%d)", item.brand, item.era)
	switch n := rng.IntN(100); {
	case n < 15:
		item.role, title = clips.PSA, fmt.Sprintf("Public service announcement (%d)", item.era)
	case n < 22:
		item.role, title = clips.Bumper, fmt.Sprintf("Commercial bumper (%d)", item.era)
	default:
		item.category = monthCategories[rng.IntN(len(monthCategories))]
	}
	if item.category == "" {
		item.brand = ""
	}
	length := 30_000
	if item.role == clips.Bumper {
		length = 5_000
	}
	item.Item = source.Item{
		ID: id, URL: "https://archive.org/details/" + id, Title: title, DurationMS: length, DurationKnown: true, Height: 480,
	}
	return item
}

// gaps is what the sets are short of, read as the app reads it.
func (m *month) gaps(ctx context.Context) (acquisition.CoverageGaps, error) {
	airings, err := m.st.FillerAirings(ctx)
	if err != nil {
		return acquisition.CoverageGaps{}, err
	}
	needs, err := m.preview.Needs(ctx, airings, monthSpacing, m.now)
	if err != nil {
		return acquisition.CoverageGaps{}, err
	}
	onTheWay, err := m.st.ClipsOnTheWay(ctx, m.now)
	if err != nil {
		return acquisition.CoverageGaps{}, err
	}
	unplaced, err := m.st.CountUnplacedArrivals(ctx, m.now.Add(-acquisition.ArrivalRest))
	if err != nil {
		return acquisition.CoverageGaps{}, err
	}
	placed, spare, err := m.st.CountKeptArrivals(ctx, m.now.Add(-acquisition.ArrivalRest))
	gaps := acquisition.NewCoverageGaps(acquisition.HoldOff(needs, unplaced), onTheWay)
	gaps.CountArrivals(placed, spare)
	return gaps, err
}

// Ingest reserves room as the app does and then downloads at once: each item becomes a clip the
// pipeline is preparing.
func (m *month) Ingest(ctx context.Context, req acquisition.IngestRequest) (string, error) {
	targets := req.AcquisitionTargets()
	wanted := make([]fetch.Source, 0, len(targets))
	for _, target := range targets {
		wanted = append(wanted, fetch.Source{Kind: fetch.Kind(target.Kind), URL: target.URL, DurationMS: target.DurationMS, Height: target.Height})
	}
	mode := storagegovernor.Automatic
	if req.AsksForRoom() {
		mode = storagegovernor.Asking
	}
	plan, err := fetch.New(fetch.Downloaders{}, m.dir, m.st, slog.New(slog.DiscardHandler)).
		WithStorageGovernor(m.governor).Prepare(ctx, wanted, mode)
	if err != nil {
		m.refused++
		return "", err
	}
	defer plan.Release()
	m.runs++
	run := acquisition.AcquisitionRun{ID: fmt.Sprintf("run-%04d", m.runs), Trigger: acquisition.TriggerSource,
		Status: acquisition.RunSuccess, StartedAt: m.now, UpdatedAt: m.now, CompletedAt: m.now}
	run.SourceID, run.Requested = targets[0].SourceID, len(targets)
	if err := m.st.UpsertAcquisitionRun(ctx, run); err != nil {
		return "", err
	}
	for _, target := range targets {
		if err := m.download(ctx, run, target); err != nil {
			return "", err
		}
	}
	m.measure()
	return run.ID, nil
}

func (m *month) download(ctx context.Context, run acquisition.AcquisitionRun, target acquisition.AcquisitionTarget) error {
	item := m.items[target.RemoteID]
	m.downloads[item.ID]++
	sum := sha256.Sum256([]byte(item.ID))
	hash := hex.EncodeToString(sum[:])
	rel := cliplibrary.ClipRelPath(hash, ".mp4")
	full := filepath.Join(m.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(full, nil, 0o600); err != nil {
		return err
	}
	if err := os.Truncate(full, monthClipBytes); err != nil {
		return err
	}
	clip := clipstore.Clip{}
	clip.Hash, clip.Path, clip.Name, clip.Role, clip.Placement = hash, rel, item.Title, item.role, clips.PlacementBreakBody
	clip.Era, clip.Audience, clip.Brand = item.era, clips.General, item.brand
	clip.Country, clip.GeographicScope, clip.TunarrProgramID = "US", clips.GeographicNational, "tunarr:"+hash
	clip.DurationMs, clip.Source, clip.Held, clip.UpdatedAt = int64(item.DurationMS), run.SourceID, true, m.now
	if item.role == clips.Bumper {
		clip.Placement = clips.PlacementBookend
	}
	if m.downloads[item.ID] > 1 {
		if err := m.comeBack(ctx, hash, run.ID); err != nil {
			return err
		}
	}
	if err := m.st.UpsertClip(ctx, clip); err != nil {
		return err
	}
	if err := m.st.ClearDownload(ctx, acquisition.RemoteIdentity{Provider: "archive", SourceID: run.SourceID, RemoteID: item.ID}.Key()); err != nil {
		return err
	}
	if item.category != "" {
		if err := m.st.SetClipTags(ctx, hash, []string{item.category}); err != nil {
			return err
		}
	}
	if err := m.st.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{{
		ID: run.ID + "/" + item.ID, AcquisitionID: run.ID, SourceID: run.SourceID, Provider: "archive", RemoteID: item.ID,
		SourceURL: item.URL, MediaPath: rel, ClipHash: hash, Gap: target.Gap,
		StagingPath: ".loomarr-acquisitions/" + run.ID + "/" + item.ID + ".mp4", SidecarPath: item.ID + ".info.json",
		MediaSHA256: hash, MediaBytes: monthClipBytes, State: acquisition.ArtifactConsumed, CompletedAt: m.now, UpdatedAt: m.now,
	}}); err != nil {
		return err
	}
	row := pipelinestate.ClipPipeline{ClipHash: hash, AcquisitionID: run.ID, Stage: pipelinestate.StageFinish,
		Status: pipelinestate.StatusRunning, Disposition: pipelinestate.DispositionRunning, EnrolledAt: m.now, UpdatedAt: m.now}
	for _, stage := range pipelinestate.StageOrder[:len(pipelinestate.StageOrder)-1] {
		row.Stages = append(row.Stages, pipelinestate.StageRecord{Stage: stage, Status: pipelinestate.StatusDone, At: m.now})
	}
	m.preparing = append(m.preparing, preparingClip{row: row, item: item, placement: clip.Placement})
	return m.st.UpsertClipPipeline(ctx, row)
}

// comeBack takes back a clip that was let go and downloaded again, as the folder sync does, and checks
// that it had its rest.
func (m *month) comeBack(ctx context.Context, hash, runID string) error {
	row, found, err := m.st.GetClipPipeline(ctx, hash)
	if err != nil {
		return err
	}
	if !found || row.FilesDeletedAt.IsZero() || m.now.Sub(row.FilesDeletedAt) < m.rest {
		m.t.Errorf("%s was downloaded again at %v, let go at %v, want it away for %v", hash, m.now, row.FilesDeletedAt, m.rest)
	}
	was, err := m.st.GetClip(ctx, hash)
	if err != nil {
		return err
	}
	m.returned[hash] = was.PlayCount
	if back, err := m.st.ReadmitClip(ctx, hash, runID, m.now); err != nil || !back {
		return fmt.Errorf("the clip was not taken back: %v, %w", back, err)
	}
	return nil
}

// preparingClip is a downloaded clip on the pipeline's last rung.
type preparingClip struct {
	row       pipelinestate.ClipPipeline
	item      *monthItem
	placement clips.Placement
}

// prepare finishes what the last tick downloaded: a usable clip goes on air, the rest are refused.
func (m *month) prepare(ctx context.Context) error {
	for _, c := range m.preparing {
		row := c.row
		row.UpdatedAt = m.now
		if c.item.unusable {
			row.Disposition, row.RejectReason = pipelinestate.DispositionRejected, pipelinestate.ReasonUnplayable
			if err := m.st.UpsertClipPipeline(ctx, row); err != nil {
				return err
			}
			if _, err := m.st.SetClipsRemoved(ctx, []string{cliplibrary.ClipRelPath(row.ClipHash, ".mp4")}, m.now); err != nil {
				return err
			}
			continue
		}
		row.Status, row.Disposition = pipelinestate.StatusDone, pipelinestate.DispositionReady
		row.Stages = append(row.Stages, pipelinestate.StageRecord{Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone, At: m.now})
		if err := m.st.CommitFillerReady(ctx, filler.ReadyCommit{Pipeline: row, Event: filler.ReadyEvent{
			ID: "ready:" + row.ClipHash, ClipHash: row.ClipHash, AcquisitionID: row.AcquisitionID,
			Enrollment: filler.Enrollment{Kind: filler.EnrollmentAcquisition, Reference: row.AcquisitionID},
			Placement:  c.placement, CreatedAt: m.now,
		}}); err != nil {
			return err
		}
		m.uncompared = append(m.uncompared, c)
	}
	m.preparing = nil
	return nil
}

// watch airs one channel's breaks from now for a while. It counts the ads, and those that had already
// aired that evening: a bumper is meant to come round again.
func (m *month) watch(ctx context.Context, channel string, long time.Duration) (repeats, ads int, err error) {
	seen := map[string]bool{}
	for end := m.now.Add(long); m.now.Before(end); m.now = m.now.Add(monthBreakEvery) {
		p, err := m.preview.PreviewAt(ctx, channel, pod.BreakSlot{Start: m.now, Length: monthBreak})
		if err != nil {
			return 0, 0, err
		}
		at := m.now
		for _, e := range p.Entries {
			if e.Hash == "" {
				continue
			}
			if pod.LineOf(e.Role) != pod.LineBookends {
				if seen[e.Hash] {
					repeats++
				}
				seen[e.Hash], ads = true, ads+1
			}
			if _, err := m.st.RecordClipPlay(ctx, channel, e.Hash, at, at); err != nil {
				return 0, 0, err
			}
			at = at.Add(time.Duration(e.DurationMs) * time.Millisecond)
		}
	}
	return repeats, ads, nil
}

func (m *month) used() int64 {
	var total int64
	err := filepath.WalkDir(m.dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err == nil {
			total += info.Size()
		}
		return err
	})
	if err != nil {
		m.t.Fatal(err)
	}
	return total
}

// measure replaces the governor with one that has just measured the folder. The running app's does so
// every ten minutes, and counts what downloads write as they go; here a download is there at once. A
// new one forgets the last reservation refused, so what upkeep makes room for is what fetching waits for.
func (m *month) measure() {
	m.t.Helper()
	var err error
	m.governor, err = storagegovernor.NewFilesystem(
		[]storagegovernor.ManagedRoot{{Path: m.dir, Domain: storagegovernor.DomainFiller}},
		func(storagegovernor.Domain) storagegovernor.Policy {
			return storagegovernor.Policy{SoftBudgetBytes: m.budget}
		})
	if err != nil {
		m.t.Fatal(err)
	}
}

// onLists is the clips on the channels' Tunarr lists, by hash.
func (m *month) onLists(ctx context.Context) []string {
	m.t.Helper()
	programs, err := m.tunarr.FillerListPrograms(ctx, m.channels)
	if err != nil {
		m.t.Fatal(err)
	}
	slices.Sort(programs)
	var out []string
	for _, id := range slices.Compact(programs) {
		out = append(out, strings.TrimPrefix(id, "tunarr:"))
	}
	return out
}

// reconcile gives every channel the list it is due, as the app's reconcile does, after adding a tick to
// the time of each clip that was on one.
func (m *month) reconcile(ctx context.Context) error {
	for _, hash := range m.onLists(ctx) {
		m.listed[hash] += monthTick
	}
	for _, id := range m.channels {
		ch, err := m.st.GetChannel(ctx, id)
		if err != nil {
			return err
		}
		ids, _ := m.pods.BuildFillerList(ctx, id, channels.PodSeed(id), channels.SelectionForChannel(ch))
		if err := m.tunarr.EnsureFillerList(ctx, ch.TunarrID, ids, tunarr.FillerListPolicy{}); err != nil {
			return err
		}
	}
	return nil
}

// playThroughTunarr hands every channel to Tunarr, which has it under the channel's own id.
func (m *month) playThroughTunarr() {
	m.t.Helper()
	m.tunarr = tunarrtest.NewTunarr()
	for _, id := range m.channels {
		ch, err := m.st.GetChannel(m.t.Context(), id)
		if err != nil {
			m.t.Fatal(err)
		}
		ch.TunarrID = id
		if _, err := m.st.SaveChannel(m.t.Context(), ch); err != nil {
			m.t.Fatal(err)
		}
	}
}

// tick runs the jobs once: the pipeline, reconcile where Tunarr plays the channels, fetching, then upkeep.
func (m *month) tick(ctx context.Context) {
	m.t.Helper()
	if err := m.prepare(ctx); err != nil {
		m.t.Fatal(err)
	}
	var lists Tunarr
	if m.tunarr != nil {
		if err := m.reconcile(ctx); err != nil {
			m.t.Fatal(err)
		}
		lists = Tunarr{
			Lists:    m.tunarr.FillerListPrograms,
			Names:    func(context.Context) (map[string]string, error) { return nil, nil },
			Backends: func(context.Context) ([]string, error) { return []string{schedule.PlayoutBackendTunarr}, nil },
		}
	}
	m.measure()
	if !m.fetchingOff {
		if _, err := m.fetcher.Run(ctx); err != nil {
			m.t.Fatal(err)
		}
	}
	clock := func() time.Time { return m.now }
	bin := quarantine.New(m.dir, clock)
	job := upkeep.New(storeadapter.NewUpkeep(m.st), bin, noStaging{}, m.dir, clock, slog.New(slog.DiscardHandler)).
		WithRoom(New(m.governor, m.fetcher, m.dir, m.st, m.preview, monthTimeline{}, lists, func() time.Duration { return monthSpacing }, clock))
	if _, err := job.Run(ctx); err != nil {
		m.t.Fatal(err)
	}
	if m.tunarr != nil {
		onAir := m.onAir(ctx)
		for _, hash := range m.onLists(ctx) {
			if _, ok := onAir[hash]; !ok {
				m.t.Errorf("%v: %s was let go while Tunarr had it on a list", m.now, hash)
			}
		}
	}
	if err := m.identify(ctx); err != nil {
		m.t.Fatal(err)
	}
}

// identify compares what has gone on air since the last tick with the rest, as the identity job does:
// a copy is merged into an ad the library holds, and its file deleted. It runs after upkeep, so upkeep
// meets every copy while it is still on air.
func (m *month) identify(ctx context.Context) error {
	for _, c := range m.uncompared {
		hash := c.row.ClipHash
		if !c.item.copied {
			if err := m.st.MarkClipsCompared(ctx, []string{hash}); err != nil {
				return err
			}
			continue
		}
		others := m.onAir(ctx)
		if _, on := others[hash]; !on {
			continue
		}
		for _, other := range m.uncompared {
			delete(others, other.row.ClipHash)
		}
		if err := m.st.MergeInferiorCopy(ctx, clipstore.InferiorCopy{ClipHash: hash, SourceHash: hash,
			SurvivorHash: slices.Min(slices.Collect(maps.Keys(others))), DecidedAt: m.now}); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(m.dir, filepath.FromSlash(cliplibrary.ClipRelPath(hash, ".mp4")))); err != nil {
			return err
		}
		m.copies++
	}
	m.uncompared = nil
	return nil
}

type noStaging struct{}

func (noStaging) Clean(context.Context) (acquisition.StorageCleanupResult, error) {
	return acquisition.StorageCleanupResult{}, nil
}

// monthDay is what one simulated day came to.
type monthDay struct {
	got     int   // clips downloaded
	refused int   // batches there was not room for all of
	gone    int   // clips on air in the morning that were let go by the evening
	early   int   // those of them that were not worn
	short   int   // what the sets lack at the end of the day
	due     int   // worn ads the sets still count, for want of a fresh one
	used    int64 // clips' worth of disk in use, quarantine included
	repeats int   // ads that aired twice in the evening
	ads     int   // ads that aired in the evening
}

// onAir is how often each clip on air has aired since it arrived, or last came back.
func (m *month) onAir(ctx context.Context) map[string]int64 {
	m.t.Helper()
	list, err := m.st.ListClips(ctx, clipstore.ClipFilter{})
	if err != nil {
		m.t.Fatal(err)
	}
	out := make(map[string]int64, len(list))
	for _, c := range list {
		out[c.Hash] = c.PlayCount - m.returned[c.Hash]
	}
	return out
}

// day runs one day's jobs and then, unless Tunarr plays the channels, watches one for the evening.
func (m *month) day(ctx context.Context) monthDay {
	m.t.Helper()
	morning := m.now
	refused, had, before := m.refused, len(m.downloads), m.onAir(ctx)
	for i := range 4 {
		m.now = morning.Add(time.Duration(i) * monthTick)
		m.tick(ctx)
	}
	d := monthDay{got: len(m.downloads) - had, refused: m.refused - refused, used: m.used() / monthClipBytes}
	after := m.onAir(ctx)
	for hash, aired := range before {
		if _, ok := after[hash]; !ok {
			d.gone++
			if !m.wearsAfter.Out(aired, m.listed[hash]) {
				d.early++
			}
		}
	}
	m.now = m.now.Add(time.Hour)
	m.evenings++
	if m.tunarr == nil {
		var err error
		if d.repeats, d.ads, err = m.watch(ctx, m.channels[m.evenings%len(m.channels)], 4*time.Hour); err != nil {
			m.t.Fatal(err)
		}
	}
	wanted, err := m.gaps(ctx)
	if err != nil {
		m.t.Fatal(err)
	}
	// Read as if nothing wore out, what is wanted is what the recipes lack.
	wearsAfter := m.wearsAfter
	m.wearsAfter = clips.Wear{}
	lacking, err := m.gaps(ctx)
	if err != nil {
		m.t.Fatal(err)
	}
	m.wearsAfter = wearsAfter
	d.short, d.due = lacking.Short(), wanted.Short()-lacking.Short()
	m.now = morning.Add(24 * time.Hour)
	return d
}

// The whole loop over five weeks, past the day the household's own evenings size its sets, for ads that
// never wear out: fetching fills the sets and stops, disk stays inside its allowance, and nothing is
// let go only to be fetched again (#5142).
func TestAMonthOfFetchingAndLettingGoSettles(t *testing.T) {
	if testing.Short() || raceEnabled {
		// Under -race it takes four minutes; CI runs it in the package's plain run (RACE_AND_PLAIN).
		t.Skip("simulates five weeks of three households")
	}
	const days = 35
	for _, tc := range []struct {
		name string
		// budget is the allowance in clips. The three channels' two sets need about 165.
		budget int64
		// movesOn is the day the channel of the eighties turns to the two-thousands, 0 for never.
		movesOn int
		// filledBy is how many days in, and again after movesOn, the sets lack no more than lacks:
		// nothing, unless there is no room for all they need.
		filledBy, lacks int
		// quietFrom is the day from which nothing is downloaded or let go, and no room is waited for
		// unless the sets still lack something.
		quietFrom int
	}{
		{name: "room to spare", budget: 400, filledBy: 4, quietFrom: 14},
		{name: "less room than the sets need", budget: 120, filledBy: 8, lacks: 55, quietFrom: 21},
		{name: "a channel moves to another decade", budget: 200, movesOn: 15, filledBy: 7, quietFrom: 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			m := newMonth(t, tc.budget*monthClipBytes, 300, [2]int{1980, 1989}, [2]int{1990, 1999}, [2]int{1990, 1999})
			gone := 0
			for n := 1; n <= days; n++ {
				if n == tc.movesOn {
					m.setChannel(0, [2]int{2000, 2009})
				}
				d := m.day(ctx)
				gone += d.gone
				t.Logf("day %2d: %+v", n, d)
				if d.used > tc.budget {
					t.Errorf("day %d: %d clips' worth of disk in use, over the allowance of %d", n, d.used, tc.budget)
				}
				if d.ads == 0 {
					t.Errorf("day %d: no ad aired", n)
				}
				if n >= tc.filledBy && (n < tc.movesOn || n >= tc.movesOn+tc.filledBy) {
					if d.short > tc.lacks {
						t.Errorf("day %d: the sets are still short of %d clips, want at most %d", n, d.short, tc.lacks)
					}
					if d.repeats > 0 {
						t.Errorf("day %d: %d of %d ads aired twice in the evening", n, d.repeats, d.ads)
					}
				}
				if n >= tc.quietFrom {
					if d.got+d.gone > 0 {
						t.Errorf("day %d: %d clips downloaded and %d let go, want the library settled", n, d.got, d.gone)
					}
					if waiting := m.fetcher.WaitingForRoom().Bytes; tc.lacks == 0 && waiting > 0 {
						t.Errorf("day %d: full sets still wait for %d bytes of room", n, waiting)
					}
				}
			}
			for id, n := range m.downloads {
				if n > 1 {
					t.Errorf("%s was downloaded %d times", id, n)
				}
			}
			if tc.movesOn > 0 && gone == 0 {
				t.Error("nothing on air was let go for the new decade, so the test proves nothing about letting go")
			}
		})
	}
}
