package app

import (
	"context"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/defectfloor"
	"github.com/loomarr/loomarr/internal/filler/identity"
	"github.com/loomarr/loomarr/internal/filler/operator"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/filler/routine"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/filler/upkeep"
	"github.com/loomarr/loomarr/internal/platform/jobs"
	"github.com/loomarr/loomarr/internal/platform/settings"
)

// fillerSyncJob declares the filler catalog sync (§10, §18.1).
//
// ⚠ **This job's declaration lives in the composition root, not with its subsystem.**
// `internal/filler` must not reach `internal/platform/store` (Tier 3), and the jobs package
// imports `store`, so a `Job()` method on Syncer would pull the store into the filler domain.
//
// So the declaration sits here, in the one package that may import both, and stays as close
// to the shape its siblings use as that rule allows.
func fillerSyncJob(s *filler.Syncer) jobs.Job {
	return jobs.Job{
		// A folder walk that hashes every file it finds, so it scales with the catalog rather
		// than with what changed — minutes on a large drop folder, well past River's 1m default.
		Timeout: jobs.LongJobTimeout,
		Name:    "filler-sync", Group: jobs.GroupFiller, Title: "Sync the filler catalogue",
		Description: "Scans configured folders and libraries so new filler becomes available for channel breaks.",
		DefaultCron: "0 */15 * * * *", ScheduleKey: settings.JobFillerSyncSchedule.Key(),
		Run: func(ctx context.Context) error { _, err := s.Sync(ctx); return err },
	}
}

type fillerPipelineRunner interface {
	Run(context.Context) error
}

// fillerFetchJob declares auto-fetch (§10 V38b) — polling registered sources for new clips.
//
// ⚠ **Its own job rather than a step inside the sync**, because the two have different failure
// modes and different appetites. The sync reads a local folder and is cheap; this one makes
// outbound requests and downloads. Folding it in would mean an archive.org outage showing up as
// "the filler catalog sync failed", and an operator pausing the sync to stop the downloading
// would also stop their own dropped-in files being noticed.
//
// A separate row on the Tasks page also means the fetch has its own last-run and its own error,
// which is what an operator asking "why is nothing arriving?" actually needs to see.
//
// Each pass first switches the curated sources for the places' nearby stations (#2059 decision 10)
// and the channels (#5142), so a place or a channel changed since the last pass is fetched for in
// this one. A failure there costs only the switch: the pass still runs with the sources as they are.
func fillerFetchJob(f *acquisition.Fetcher, curated routine.CuratedSources) jobs.Job {
	return jobs.Job{
		// yt-dlp downloading real files off the network. A single clip can exceed a minute on
		// its own, and this walks every registered source.
		Timeout: jobs.LongJobTimeout,
		Name:    "filler-fetch", Group: jobs.GroupFiller, Title: "Fetch new filler",
		Description: "Checks sources whose automatic-download schedule is due and adds new clips to Incoming.",
		// Fixed, cheap due-source wake. The user cadence lives only in filler.fetch.every and the
		// per-source policy; an idle pass makes no provider request.
		DefaultCron: "0 * * * * *",
		Run: func(ctx context.Context) error {
			curated.Run(ctx)
			_, err := f.Run(ctx)
			return err
		},
	}
}

// suitedSources reads which shipped curated sources suit the channels, and none unless the household
// lets Loomarr choose (decision 0053). It reads the setting each time, so turning it off withdraws
// the consent at the next pass.
//
// A source's country is the registered one, which the operator can correct, because the fetcher
// goes by it: judged by the list's, a corrected source would be switched on and never fetched from.
func suitedSources(set settings.Reader, registered interface {
	ListFillerSources(ctx context.Context) ([]records.FillerSource, error)
}, channels operator.PodPreview) func(context.Context) (map[string]bool, error) {
	return func(ctx context.Context) (map[string]bool, error) {
		if !settings.FillerSourceAutomatic.Get(set) {
			return nil, nil
		}
		list, err := filler.CuratedSources()
		if err != nil {
			return nil, err
		}
		rows, err := registered.ListFillerSources(ctx)
		if err != nil {
			return nil, err
		}
		country := make(map[string]string, len(rows))
		for _, row := range rows {
			country[row.ID] = row.Geography.Country
		}
		for i := range list.Sources {
			list.Sources[i].Country = country[list.Sources[i].SourceID()]
		}
		return channels.Suited(ctx, list.Sources)
	}
}

// fillerPipelineJob declares the ingest pipeline (§10 V51b) — the ONE driver that replaced
// `filler-language`, `filler-split`, `filler-transcribe` and `filler-vision`.
//
// ⚠ **Four rows became one deliberately, reversing the "its own row" reasoning above, and it is
// worth saying why the earlier argument no longer holds.** Each of those jobs was its own row so
// an operator could see it ran, pause it, and connect an effect to a cause. That works when the
// jobs are independent. They were not: they operated on the same clips, in an order nobody owned,
// and the thing an operator actually wanted to see — *where is this clip up to?* — was the one
// question four job rows could not answer, because it lives across all of them. The per-clip
// LADDER answers it, so the visibility moved to where the work is rather than being deleted.
//
// Pausing is preserved and is now more honest: pausing this row stops the whole ingest, which is
// what pausing "the expensive one" was usually trying to do anyway.
//
// ⚠ Every TWO MINUTES, far more often than the hourly sweeps it replaces, and that is affordable
// for the same reason it is necessary. A pass is bounded by the budget rather than by the catalog,
// so an idle install does one cheap work-list query; a busy one advances the next clip promptly
// instead of leaving a fresh download sitting for up to an hour. The sweeps had to be rare because
// each one re-read the entire catalog.
func fillerPipelineJob(runner fillerPipelineRunner) jobs.Job {
	return jobs.Job{
		// ⚠ **`Timeout` is not optional on this job.** It runs ffmpeg and whisper, and River's
		// default ceiling is ONE MINUTE — under which a single `blackdetect`/`silencedetect`
		// pass over a 20-minute recording (measured at 40s alone) is SIGKILLed part-way, and
		// the operator sees `signal: killed` rather than anything about time. Matched to
		// `jobs.LongJobTimeout`, which is the lease horizon: a job may run right up to the
		// point its claim would expire, and no further.
		Timeout: jobs.LongJobTimeout,
		Name:    "filler-pipeline", Group: jobs.GroupFiller, Title: "Prepare new filler",
		Description: "Prepares incoming clips for playback, then fills in useful details for clips that are ready.",
		DefaultCron: "0 */2 * * * *", ScheduleKey: settings.JobFillerPipelineSchedule.Key(),
		Run: func(ctx context.Context) error {
			if runner == nil {
				return nil
			}
			return runner.Run(ctx)
		},
	}
}

// The split-review sweep (§10 V54): expired proposals are retired and their recordings reclaimed.
//
// ⚠ **`Timeout` is not optional here** — the sweep retires proposals and reclaims their source
// recordings, real file I/O that over a large backlog exceeds River's one-minute default. The
// ceiling also routes the job to the `long` queue (derived from `Timeout > 0`, `jobs.queueFor`).
//
// ⚠ Daily, deliberately off-peak, and NOT more often. The window is measured in weeks, so a faster
// cadence buys nothing and only widens the chance of a pass landing while an operator is mid-review
// on a reel that is one hour past its expiry.
func fillerSplitSweepJob(sw *splitjob.SplitSweeper) jobs.Job {
	return jobs.Job{
		Timeout: jobs.LongJobTimeout,
		Name:    "filler-split-sweep", Group: jobs.GroupFiller, Title: "Expire split suggestions",
		Description: "Removes expired split proposals and their source recordings while retaining produced clips.",
		DefaultCron: "0 45 4 * * *", ScheduleKey: settings.JobFillerSplitSweepSchedule.Key(),
		Run: func(ctx context.Context) error { _, err := sw.Run(ctx); return err },
	}
}

// fillerIdentityJob keeps the catalog holding each ad once (#2033): it fingerprints published
// clips, folds every copy of an ad into its best copy, and links variants. Hourly, so a better
// copy that becomes ready replaces the old one within the hour; a pass only decodes clips it has
// never measured, bounded to well inside the long-queue ceiling.
func fillerIdentityJob(ci *identity.Job) jobs.Job {
	return jobs.Job{
		Timeout: jobs.LongJobTimeout,
		Name:    "filler-identity", Group: jobs.GroupFiller, Title: "Keep one copy of each ad",
		Description: "Matches copies of the same ad by picture and sound, keeps the best copy, and links cut-downs and other versions.",
		DefaultCron: "0 20 * * * *", ScheduleKey: settings.JobFillerIdentitySchedule.Key(),
		Run: func(ctx context.Context) error { _, err := ci.Run(ctx); return err },
	}
}

// fillerUpkeepJob lets filler go of what it no longer needs (#3855): fetched rejects a week old,
// fetched clips on air that have fitted no channel for a week (#5135), the original downloads of the
// ones that stay, the files of copies merged or retired a day ago (#5169), leftover download staging,
// originals and evidence copies nothing names, and quarantined files a day old. When a fetch was refused
// for want of library budget it also evicts, in order, rejects, clips that fit no channel and surplus
// beyond the evening target, and the last two when fetching stopped at the catalog limit (#5152).
// Hourly; its numbers are fixed (decision 25 of #3838), so it has no schedule setting.
func fillerUpkeepJob(u *upkeep.Job) jobs.Job {
	return jobs.Job{
		Timeout: jobs.LongJobTimeout,
		Name:    "filler-upkeep", Group: jobs.GroupFiller, Title: "Free up filler space",
		Description: "Deletes the files of ads Loomarr downloaded and turned down a week ago, and of ads none of your channels " +
			"has been able to use for a week, keeping a note of why. Also deletes the original downloads of ads " +
			"already on air, copies a better one has replaced or that failed the picture and sound check, " +
			"and leftovers from finished downloads. " +
			"When filler reaches its storage or clip limit it also makes room by letting go of ads no channel needs.",
		DefaultCron: "0 40 * * * *",
		Run:         func(ctx context.Context) error { _, err := u.Run(ctx); return err },
	}
}

// fillerDefectsJob keeps every clip's defect record current (#2034) and enforces it (#2036): it
// measures clips with no current measurement, held ones first since admission waits on them,
// re-judges records after a floor recalibration or an era correction, and retires every copy
// that fails. Every five minutes; a pass decodes within a bounded budget and leaves the rest.
func fillerDefectsJob(d *defectfloor.DefectFloor) jobs.Job {
	return jobs.Job{
		Timeout: jobs.LongJobTimeout,
		Name:    "filler-defects", Group: jobs.GroupFiller, Title: "Check ad picture and sound",
		Description: "Measures each ad's picture and sound defects against the standard for its era, removes copies that fail, and asks for a better copy.",
		DefaultCron: "0 */5 * * * *", ScheduleKey: settings.JobFillerDefectsSchedule.Key(),
		Run: func(ctx context.Context) error { _, err := d.Run(ctx); return err },
	}
}
