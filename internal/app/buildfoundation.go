package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/library/mediaserver"
	"github.com/loomarr/loomarr/internal/library/tmdb"
	"github.com/loomarr/loomarr/internal/people/secretprotection"
	"github.com/loomarr/loomarr/internal/platform/activity"
	"github.com/loomarr/loomarr/internal/platform/buildinfo"
	"github.com/loomarr/loomarr/internal/platform/diagnostics"
	"github.com/loomarr/loomarr/internal/platform/events"
	"github.com/loomarr/loomarr/internal/platform/holidayvocab"
	"github.com/loomarr/loomarr/internal/platform/jobs"
	"github.com/loomarr/loomarr/internal/platform/metrics"
	"github.com/loomarr/loomarr/internal/platform/settings"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store"
)

type foundationBuild struct {
	ready                  func() (bool, string)
	set                    resolved
	desiredSet             resolved
	appliedRestartSettings map[string]string
	fillerLayout           cliplibrary.Layout
	secrets                *settings.Secrets
	log                    *slog.Logger
	libraryClient          *mediaserver.Client
	tmdbClient             *tmdb.Client
	refreshSecretRedactor  func()
	readGeneratedSecret    func(context.Context, settings.GeneratedSecret) (string, error)
	eventBus               *events.Bus
	emitter                *eventEmitter
	jobs                   *jobs.Registry
	activity               *activity.Recorder
	diagnostics            *diagnostics.Recorder
	diagnosticEvents       *diagnostics.EventLog
	diagnosticProcesses    *diagnostics.ProcessLog
	diagnosticBundles      *diagnostics.BundleService
	clientDiagnostics      *diagnostics.ClientIngestor
	clientCrashes          *diagnostics.ClientCrashes
	processDiagnostics     *diagnostics.ProcessManager
	startup                *diagnostics.Startup
	startupReports         *diagnostics.StartupReports
	instanceID             string
	metrics                *metrics.Recorder
	protection             *secretprotection.Manager
	secretRedactor         *settings.Redactor
	storageGovernor        *storagegovernor.Governor
	// holidays is the one source of holiday definitions every consumer reads (#2030): the stored
	// holidays' snapshot, or the shipped ones with no store.
	holidays holidayvocab.Source
	// reloadHolidays rereads the snapshot after this process changes the stored holidays.
	reloadHolidays func(context.Context)
}

// buildFoundation creates the shared roots consumed by later subsystem builders. The returned
// value is immutable composition output, not a builder carried and mutated across phases.
func buildFoundation(
	rootCtx context.Context,
	st foundationStores,
	db databaseHandle,
	log *slog.Logger,
	overrides Overrides,
	owner *generationLifecycle,
) (foundationBuild, error) {
	result := foundationBuild{holidays: holidayvocab.Default, reloadHolidays: func(context.Context) {}}
	info := buildinfo.Get()
	database := string(db.dialect)
	if database == "" {
		database = "unavailable"
	}
	var databaseStats func() sql.DBStats
	if pool := db.pool; pool != nil {
		databaseStats = pool.Stats
	}
	// The source stays unset without a store.
	var counts metrics.StoreCounts
	if st.present {
		counts = metricsSource{CountStore: st.counts, TableRowStore: st.rows}
	}
	result.metrics = metrics.New(metrics.Options{
		Version: info.Version, Revision: info.Commit, Database: database,
		Store: counts, Now: time.Now, DatabaseStats: databaseStats,
	})
	instanceID := ""
	fallbackLog := log
	var secretRedactor *settings.Redactor
	result.startup = overrides.Startup
	if result.startup == nil {
		result.startup = diagnostics.NewStartup(time.Now(), 1, "dev", []diagnostics.StartupCheck{
			{Key: "database", Label: "Database", Required: true,
				Mode: diagnostics.HealthCheckContinuous, FreshFor: 3 * time.Minute},
		}, time.Now)
		if !st.present {
			result.startup.Complete("database", diagnostics.StartupFailed, "no store configured", "/settings/system/database", "")
		} else if _, err := st.settings.GetSetting(context.Background(), "healthcheck_probe"); err != nil && !errors.Is(err, store.ErrNotFound) {
			result.startup.Complete("database", diagnostics.StartupFailed, "store unreachable", "/settings/system/database", "")
		} else {
			result.startup.Complete("database", diagnostics.StartupPassed, "ready", "", "")
		}
	}
	result.ready = result.startup.Ready
	result.log = log
	// The bus comes first: the diagnostics recorder announces what it stores from its first batch.
	result.eventBus = events.NewBus()
	result.emitter = &eventEmitter{bus: result.eventBus}
	diagnosticEventsChanged, diagnosticProcessesChanged := diagnosticFramesFor(result.emitter)
	if st.present {
		// Startup retention is available as soon as the migrated store is available. Building it
		// before settings means a later settings/generated-secret failure is still retained.
		instanceID = instanceDeviceID(rootCtx, st.settings)
		result.instanceID = instanceID
		result.diagnostics = diagnostics.New(st.diagnostics, diagnostics.Options{
			OnChange: diagnosticEventsChanged,
			OnFailure: func(err error, count int) {
				fallbackLog.Error("diagnostics: persistence failed", "err", err, "records", count)
			},
		})
		owner.addStop(result.diagnostics.Close)
		result.diagnosticEvents = diagnostics.NewEventLog(st.diagnostics, time.Now).WithDropped(result.diagnostics.Dropped)
		result.clientDiagnostics = diagnostics.NewClientIngestor(result.diagnostics, time.Now)
		result.clientCrashes = diagnostics.NewClientCrashes(st.clientCrashes, time.Now)
		result.startup.AttachPersistence(result.diagnostics, instanceID)
		result.startupReports = diagnostics.NewStartupReports(result.startup, st.diagnostics, time.Now)

		holidays := holidayvocab.NewSnapshot(st.holidays, log)
		holidays.Reload(rootCtx)
		owner.goRunAfterBuild(holidays.Run)
		result.holidays, result.reloadHolidays = holidays.Current, holidays.Reload
	}
	if st.present {
		protection, err := buildSecretProtection(rootCtx, st.dataKeys, db, overrides.DataDir, log)
		if err != nil {
			result.startup.Complete(diagnostics.StartupCheckGeneratedSecrets, diagnostics.StartupFailed,
				"database secret protection could not be initialized", "/settings/system/security", "")
			return foundationBuild{}, err
		}
		result.protection = protection
		set, secrets, redactor, redactedLog, err := bootSettings(context.Background(), st.settings, protection, log, overrides.DataDir)
		if err != nil {
			result.startup.Complete(diagnostics.StartupCheckGeneratedSecrets, diagnostics.StartupFailed,
				"settings and generated secrets could not be initialized", "/settings/system/diagnostics", "")
			return foundationBuild{}, err
		}
		result.startup.Complete(diagnostics.StartupCheckGeneratedSecrets, diagnostics.StartupPassed,
			"generated secrets are available", "", "")
		result.desiredSet = set
		result.set, result.appliedRestartSettings = set.freeze(settings.NewRegistry().RestartKeys()...)
		result.fillerLayout, err = cliplibrary.NewLayout(
			settings.FillerDir.Get(result.set), settings.FillerWatchDir.Get(result.set),
		)
		if err != nil {
			return foundationBuild{}, fmt.Errorf("resolve filler storage layout: %w", err)
		}
		canonicalFillerRestartBaseline(result.appliedRestartSettings, result.fillerLayout)
		storagePolicy := func(domain storagegovernor.Domain) storagegovernor.Policy {
			switch domain {
			case storagegovernor.DomainFiller:
				budget := settings.FillerStorageLibraryBudgetGb.Get(result.set)
				if budget > 0 {
					return storagegovernor.Policy{SoftBudgetBytes: int64(budget) * storagegovernor.GiB}
				}
				return storagegovernor.Policy{AutomaticBudget: true}
			case storagegovernor.DomainDiagnostics:
				return storagegovernor.Policy{SoftBudgetBytes: int64(settings.DiagnosticsMaxStorageMb.Get(result.set)) * (1 << 20)}
			default:
				return storagegovernor.Policy{}
			}
		}
		// diagnostics.dir applies live (#1659), so its root is re-read on every measurement;
		// the filler folders stay restart-scoped. The boot check still refuses overlapping roots.
		managedRoots := func() []storagegovernor.ManagedRoot {
			return []storagegovernor.ManagedRoot{
				{Path: result.fillerLayout.ClipDir(), Domain: storagegovernor.DomainFiller},
				{Path: result.fillerLayout.WatchDir(), Domain: storagegovernor.DomainFiller},
				{Path: settings.DiagnosticsDir.Get(result.set), Domain: storagegovernor.DomainDiagnostics},
			}
		}
		if _, err = storagegovernor.NewFilesystem(managedRoots(), storagePolicy); err == nil {
			result.storageGovernor = storagegovernor.NewFilesystemLive(managedRoots, storagePolicy)
		}
		if err != nil {
			// Keep one fail-closed authority even when the configured roots are ambiguous. Callers
			// receive capacity_unavailable rather than silently returning to ungoverned writes.
			fallbackLog.Error("storage governor is unavailable", "err", err)
			result.storageGovernor = storagegovernor.New(nil, storagePolicy)
		} else if overrides.StorageMeter != nil {
			result.storageGovernor = storagegovernor.New(overrides.StorageMeter, storagePolicy)
		}
		result.secrets = secrets
		result.log = redactedLog
		fallbackLog = redactedLog
		secretRedactor = redactor
		result.secretRedactor = redactor
		result.libraryClient = mediaserver.NewDynamicObserved(result.set.libraryConn(), instanceID, result.metrics)
		key := func() string { return settings.TMDBAPIKey.Get(result.set) }
		if overrides.TMDBBaseURL != "" {
			result.tmdbClient = tmdb.NewDynamicWithBaseObserved(overrides.TMDBBaseURL, key, result.metrics)
		} else {
			result.tmdbClient = tmdb.NewDynamicObserved(key, result.metrics)
		}
		result.refreshSecretRedactor = func() {
			redactor.Set(collectSecrets(settings.NewRegistry(), result.set.svc, secrets))
		}
	} else {
		result.startup.Complete(diagnostics.StartupCheckGeneratedSecrets, diagnostics.StartupSkipped,
			"database unavailable", "/settings/system/diagnostics", "")
		result.log = log
		result.refreshSecretRedactor = func() {}
	}
	result.readGeneratedSecret = func(ctx context.Context, secret settings.GeneratedSecret) (string, error) {
		return currentGeneratedSecret(
			ctx, db.dialect, result.secrets, secret, result.refreshSecretRedactor,
		)
	}
	result.startup.SetHealthNotifier(result.emitter.HealthChanged)
	result.jobs = jobs.NewRegistry()
	if st.present {
		// Dynamic secret redaction wraps the fan-out rather than only stdout. Both durable events
		// and JSON output therefore receive the same scrubbed record, while the recorder failure
		// hook above retains its permanently stdout-only logger.
		result.log = slog.New(secretRedactor.Handler(diagnostics.NewSlogHandler(log.Handler(), result.diagnostics)))
		slog.SetDefault(result.log)
		result.activity = activity.New(st.activity, result.log).WithNotifier(result.emitter)
		// Before this process records any run: whatever the previous process left "running" is
		// orphaned (#1401). Best-effort, like the recorder itself.
		if n, err := st.diagnostics.FinalizeStaleDiagnosticProcessRuns(rootCtx, instanceID, time.Now()); err != nil {
			fallbackLog.Error("diagnostics: could not finalize stale process runs", "err", err)
		} else if n > 0 {
			fallbackLog.Info("diagnostics: finalized process runs left running by a previous process", "count", n)
		}
		diagnosticsDir := func() string { return settings.DiagnosticsDir.Get(result.set) }
		result.processDiagnostics = diagnostics.NewProcessManager(st.diagnostics, result.diagnostics, diagnostics.ProcessOptions{
			OutputDirFunc: diagnosticsDir, InstanceID: instanceID,
			Storage:   result.storageGovernor,
			OnChange:  diagnosticProcessesChanged,
			OnFailure: func(err error) { fallbackLog.Error("diagnostics: process recorder failed", "err", err) },
		})
		result.diagnosticProcesses = diagnostics.NewProcessLog(st.diagnostics, diagnostics.ProcessReadOptions{
			OutputDirFunc: diagnosticsDir, Now: time.Now,
		})
		owner.addStop(result.processDiagnostics.Close)
	} else {
		slog.SetDefault(result.log)
	}
	if result.startupReports == nil {
		result.startupReports = diagnostics.NewStartupReports(result.startup, nil, time.Now)
	}
	if result.diagnosticEvents != nil && result.diagnosticProcesses != nil {
		result.diagnosticBundles = diagnostics.NewBundleService(diagnostics.BundleOptions{
			Events: result.diagnosticEvents, Processes: result.diagnosticProcesses,
			Health: result.startupReports.Health, Build: func() diagnostics.BundleBuild {
				info := buildinfo.Get()
				return diagnostics.BundleBuild{Version: info.Version, Commit: info.Commit, BuiltAt: info.BuiltAt, Dirty: info.Dirty}
			}, Now: time.Now,
		})
	}
	return result, nil
}
