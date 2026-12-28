// Package app is the composition root: it wires every subsystem from an open
// store into the API handler that cmd/loomarr serves and the integration tests
// drive. Keeping it importable (not package main) is what lets tests exercise
// the REAL wiring end to end (§21), and keeps cmd/loomarr a thin entrypoint.
package app

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/filler/operator"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/people/notifications"
	"github.com/loomarr/loomarr/internal/platform/currenthealth"
	"github.com/loomarr/loomarr/internal/platform/diagnostics"
	"github.com/loomarr/loomarr/internal/platform/llm"
	"github.com/loomarr/loomarr/internal/platform/settings"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/storedb"
	hostcapability "github.com/loomarr/loomarr/internal/playout/capability"
	"github.com/loomarr/loomarr/internal/playout/classprobe"
	"github.com/loomarr/loomarr/internal/playout/resolve"
	"github.com/loomarr/loomarr/internal/playout/tunarr"
)

// Overrides injects the two in-process boundaries (the Tunarr push target and the
// LLM provider) for tests. Both nil ⇒ the real URL-built adapters (production).
type Overrides struct {
	// DataDir is the boot-configured data directory (config.Config.DataDir): where the generated
	// installation key lives and what the storage-directory settings default beneath.
	DataDir string
	// Startup is the process-owned report for this application generation. nil creates a minimal
	// embedded-build report so /readyz still derives from the same state object in tests.
	Startup    *diagnostics.Startup
	Programmer tunarr.Adapter // nil ⇒ tunarr.NewDynamic(live Tunarr config)
	LLM        llm.Provider   // nil ⇒ the Swappable from buildLLM
	// NotificationHTTP redirects provider requests to a hermetic transport in composition tests.
	// nil uses the bounded production HTTP client owned by notifications.
	NotificationHTTP notifications.HTTPDoer
	// TMDBBaseURL redirects the real dynamic TMDB adapter to a stand-in: the integration
	// harness's in-process double, or the demo library's via LOOMARR_TMDB_BASE_URL (#1941).
	// The credential still comes from live settings, so composition stays the same.
	TMDBBaseURL string // empty ⇒ https://api.themoviedb.org/3
	// StorageMeter stands in for the host's disks in composition tests, whose own disk has any
	// amount of room. nil measures the real ones.
	StorageMeter storagegovernor.Meter
	// DevLogin mounts POST /v1/auth/dev-login (§11). run() sets it from
	// LOOMARR_DEV_LOGIN; it rides Overrides so the §19 negative tests can build a
	// handler BOTH ways through the real composition root, rather than asserting
	// against a hand-rolled router that could drift from what production mounts.
	DevLogin bool
	// Pprof mounts /debug/pprof/* (§7). Rides Overrides alongside DevLogin for the same
	// reason: run() sets it from LOOMARR_PPROF, and a test can build a handler either way
	// through the real composition root.
	Pprof bool
	// CapacityProbe runs the playout capacity probe and tone-map self-check (#1512): it generates
	// test clips and runs ffmpeg for about half a minute at boot, and again once the host has
	// settled. run() sets it; composition tests leave it off so building an app never starts encoders.
	CapacityProbe bool
	// PlayoutMaxChannels and PlayoutMeasuredCosts give playout a capacity before any encoder trial
	// or class probe. Composition tests set them; run() leaves them zero.
	PlayoutMaxChannels   int
	PlayoutMeasuredCosts *classprobe.MeasuredCosts
	// MetricsToken is the Prometheus scrape bearer for /metrics (§7). run() sets it from
	// LOOMARR_METRICS_TOKEN[_FILE]; empty ⇒ the endpoint refuses (fail closed).
	MetricsToken string
	// DemoUsername and DemoPassword are the demo site's public sign-in (#2268). run() sets them
	// from LOOMARR_DEMO_USERNAME/_PASSWORD; empty ⇒ not a demo site.
	DemoUsername, DemoPassword string
	// Restart asks the process to rebuild itself in place (§9.2). nil ⇒ the restart
	// routes report 501 rather than pretending: an embedded or test-built handler has no
	// loop behind it, and a button that silently does nothing is worse than an absent one.
	//
	// A func rather than a channel so the API package never learns how restarting works —
	// only main owns the generation loop. It must NOT block: the handler calls it while
	// responding, and the drain it triggers cannot begin until that response is written.
	Restart func()
	// DatabaseMigration asks the process-owned generation loop to drain the current
	// handler and perform a SQLite→Postgres migration after every old-generation
	// writer has stopped. nil keeps the database service fail-closed in embedded tests.
	DatabaseMigration func(string) error
	// DatabaseMigrationError carries a failed attempt into the replacement SQLite
	// generation, where the database status endpoint can explain why it stayed put.
	DatabaseMigrationError string
	// ImageWorkerExecutable selects the required Rust image worker in tests and embedded builds.
	// Empty resolves LOOMARR_IMAGE_WORKER, then the sibling/local/PATH-installed release binary.
	ImageWorkerExecutable string
	// TunerPublishingDisabled is config.Config.TunerPublishingDisabled: the env-only agent-lane
	// flag (#1555) that stops this process adding or retiring a Live TV tuner on the media
	// server its library.* settings point at. It rides Overrides, not a setting, so nothing
	// the Settings UI saves can turn it off.
	TunerPublishingDisabled bool
}

// Build wires every subsystem from the already-open store + logger and returns one
// lifecycle-owned application generation. It is the seam run() (production) and the integration
// harness (tests) both call, so tests drive the real composition rather than a copy. It does not
// open/close the store, read process config, listen, or handle signals; those stay in run().
//
// # Why composition uses functions instead of a builder object
//
// Each subsystem builder takes immutable inputs and returns a concrete result. A shared mutable
// builder would widen intermediate values into fields whose validity depends on call order and
// trade compile-time use-before-assignment errors for runtime nils. The short ordered assembly in
// buildHandler keeps the dependency direction visible; the few deliberate late connections remain
// explicit at their owning seams (§14.1).
//
// # The nil-store path is deliberate
//
// Most sections sit inside `if st != nil`. That guard is not defensive habit: a container
// started without DATABASE_URL must still build a handler and answer /readyz with the reason,
// rather than crash-looping past the probe that would explain the problem. See
// TestBuildWithoutStoreServesReadinessInsteadOfPanicking — the nesting is the price of
// that behaviour.
//
// # Builder map (in dependency order — later builders consume earlier results)
//
//	foundation    readiness, settings, clients, events, jobs
//	provisioning  acquisition, availability, retention
//	channels      scheduler, Tunarr, Live TV, backend view
//	playout       sessions, resolver, HLS, lifecycle
//	approval      the one approved-proposal to channel path
//	suggestions   LLM, catalog, grounding, search, images
//	filler        catalog sync and pod assembly
//	operations    auth, backup, settings, restart, River
//	HTTP          the single api.Options assembly point
const replicaSettingsRefreshInterval = 30 * time.Second

// internalPlayoutNeedsPublicURL reports whether the boot path should warn that internal
// playout has no reachable base URL. Callers invoke it only inside the internal-playout branch,
// so the sole question here is whether server.public_url is effectively empty — whitespace is
// treated as unset because a blank env value round-trips to "  " through some shells and is not
// a usable URL. (beta-readiness D-4.)
func internalPlayoutNeedsPublicURL(publicURL string) bool {
	return strings.TrimSpace(publicURL) == ""
}

func trackReplicaSettingsRefresh(
	owner *generationLifecycle,
	dialect storedb.Dialect,
	svc *settings.Service,
	interval time.Duration,
	after func(),
) bool {
	if !store.SupportsReplicas(dialect) || svc == nil {
		return false
	}
	owner.goRun(func(ctx context.Context) { svc.RefreshEvery(ctx, interval, after) })
	return true
}

func buildHandler(
	rootCtx context.Context,
	st records.Combined,
	log *slog.Logger,
	ov Overrides,
	owner *generationLifecycle,
	capturePlayoutResolver func(*resolve.Resolver, *hostcapability.Host),
) (http.Handler, *slog.Logger, func() string, error) {
	foundation, err := buildFoundation(rootCtx, newFoundationStores(st), databaseOf(st), log, ov, owner)
	if err != nil {
		return nil, nil, nil, err
	}
	// Every later builder completes checks on the exact state /readyz uses. Embedded callers may
	// omit the override, in which case foundation created that state for them.
	ov.Startup = foundation.startup
	set, desiredSet := foundation.set, foundation.desiredSet
	fillerLayout := foundation.fillerLayout
	secrets, log := foundation.secrets, foundation.log
	libraryClient, tmdbClient := foundation.libraryClient, foundation.tmdbClient
	refreshSecretRedactor, readGeneratedSecret := foundation.refreshSecretRedactor, foundation.readGeneratedSecret
	eventBus, emitter := foundation.eventBus, foundation.emitter
	jobReg, activityRec := foundation.jobs, foundation.activity
	// Channel watermarks (#1512): the channel packager asks for a programme's bug. The image
	// service a custom upload is read from is bound once the suggestions build makes it.
	// One household calendar (#2030): the channel engine, the on-screen logo and the commercial
	// breaks date holidays alike.
	calendar := householdCalendar(set, foundation.holidays, log)
	watermarks := newChannelWatermarks(owner, st, set, calendar, foundation.diagnostics, log)
	// The image worker decodes burned-in subtitle tracks; it is certified after playout is built and
	// bound below, before the server takes a request.
	subtitleDecoder := &subtitleWorkerDecoder{}

	buildProvisioning(newProvisioningStores(st), set, libraryClient, emitter, jobReg, activityRec,
		foundation.processDiagnostics, log, foundation.metrics)

	// One filler pod assembler: the channel engine fills breaks with it, internal playout airs
	// them from its preview and the filler subsystem previews pods through it. It reads nothing at
	// construction.
	var pods *pod.Adapter
	var podPreview resolve.PodPreviewer
	if st != nil {
		pods = buildPodAdapter(newPodStores(st), set, calendar, log).WithMetrics(foundation.metrics)
		podPreview = operator.NewPodPreview(st, pods)
	}

	core := buildCore{
		ctx: rootCtx, settings: set, overrides: ov, owner: owner,
		libraryClient: libraryClient, secrets: secrets, readGeneratedSecret: readGeneratedSecret,
		events: eventBus, emitter: emitter, jobs: jobReg, log: log, metrics: foundation.metrics,
	}
	channelsBuilt, err := buildChannels(channelsInput{
		buildCore: core, stores: newChannelsStores(st), invalidations: invalidationsOf(st),
		capturePlayoutResolver: capturePlayoutResolver, activity: activityRec,
		fillerLayout: fillerLayout, processDiagnostics: foundation.processDiagnostics,
		storageGovernor: foundation.storageGovernor, watermarks: watermarks, calendar: calendar,
		subtitleDecoder: subtitleDecoder, pods: pods, tmdb: tmdbClient, podPreview: podPreview,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	channelSvc := channelsBuilt.channelService
	appliedBackendContext := channelsBuilt.appliedBackend
	playoutRes, chanNumbers := channelsBuilt.playoutResolver, channelsBuilt.channelNumbers
	setResidentVRAM := channelsBuilt.setResidentVRAM

	approval := buildApproval(newApprovalStores(st), channelSvc, playoutRes, activityRec, chanNumbers, emitter, libraryClient, foundation.holidays, log)
	proposalApprover := approval.approver

	// One count of interactive LLM work (suggestions) that background filler vision yields to (#1508).
	interactiveLLM := &llm.InteractiveGate{}
	suggestions, err := buildSuggestions(
		rootCtx, st, set, ov, eventBus, emitter, jobReg, fillerLayout, activityRec, log,
		libraryClient, tmdbClient, channelSvc, proposalApprover, owner,
		foundation.metrics, foundation.holidays, interactiveLLM,
	)
	if err != nil {
		return nil, nil, nil, err
	}
	watermarks.withOriginals(suggestions.images)
	subtitleDecoder.bind(suggestions.imageWorker)
	fillers := buildFillerSubsystem(
		st, set, fillerLayout, log, libraryClient, eventBus, emitter, jobReg, playoutRes, channelsBuilt.playoutHost, channelsBuilt.playoutGuide, channelsBuilt.checkpoint, channelSvc,
		foundation.processDiagnostics, foundation.storageGovernor, foundation.metrics, suggestions.images,
		playbackHeadroomFor(channelsBuilt.resourceBudget), owner, foundation.reloadHolidays,
		interactiveLLM, pods,
	)
	offerCuratedSources(rootCtx, newCuratedStores(st), log)
	healthProbes := connectionTests(set, libraryClient, tmdbClient)
	// Not a setup connection test: the public address is checked only as a health fact.
	healthProbes[diagnostics.StartupCheckPublicURL] = currenthealth.PublicURLProbe(set, &http.Client{Timeout: currenthealth.IntegrationTimeout})
	currenthealth.CompleteStartupIntegrations(rootCtx, foundation.startup, set, healthProbes)
	healthRunner := currenthealth.NewRunner(foundation.startup, st, set, healthProbes)
	jobReg.Add(healthRunner.Job())
	foundation.startup.Complete(diagnostics.StartupCheckScheduledTasks, diagnostics.StartupSkipped,
		"checked by Current Health once the scheduler is running", currenthealth.ScheduledTasksRoute, "")

	operations, err := buildOperations(operationsInput{
		buildCore: core, stores: newOperationsStores(st), database: databaseOf(st), desiredSettings: desiredSet, refreshSecretRedactor: refreshSecretRedactor,
		tmdbClient: tmdbClient, playoutGuide: channelsBuilt.playoutGuide, appliedBackend: appliedBackendContext,
		protection: foundation.protection, secretRedactor: foundation.secretRedactor,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	if operations.scheduler != nil {
		healthRunner.WatchTasks(operations.scheduler)
	}
	emitter.setNotifications(operations.productNotifications)
	if playoutRes != nil {
		setResidentVRAM(operations.residentLLM.probe)
	}

	handler := buildHTTP(httpBuild{
		rootCtx: rootCtx, owner: owner, store: st, log: log, overrides: ov, foundation: foundation,
		channels: channelsBuilt, approval: approval, suggestions: suggestions, fillers: fillers,
		auth: operations.auth, backups: operations.backups, watermarks: watermarks,
		restart: operations.restart, bootConfig: operations.bootConfig,
		guide: operations.guide, settings: operations.settings,
		notificationDestinations: operations.notificationDestinations,
		webPushPublicKey:         operations.webPushPublicKey,
		invitationDelivery:       operations.invitationDelivery, passwordRecovery: operations.passwordRecovery,
		liveSettings:      operations.liveSettings,
		libraryConfigured: operations.libraryConfigured, jobs: operations.jobs,
		database: operations.database, residentLLM: operations.residentLLM,
		library: buildLibrary(st, foundation.set, libraryBuild{
			lib: libraryClient, watched: channelsBuilt.watched,
			ffmpegPath: settings.PlayoutFFmpegPath.Get(foundation.set), processes: foundation.processDiagnostics,
			images:     suggestions.images,
			hookSecret: secrets.ArrWebhookSecret(), notify: libraryNotifierOf(operations.productNotifications),
			tmdb: tmdbClient, frames: emitter, log: log, owner: owner,
		}),
	})
	// SQLite is single-process by contract, so its settings snapshot changes only
	// through this process's writes and needs no polling reads. Postgres permits
	// ordinary replicas; one cancellable refresher per application generation keeps
	// their complete runtime snapshot within the documented ~30-second bound.
	trackReplicaSettingsRefresh(owner, store.DialectOf(st), set.svc,
		replicaSettingsRefreshInterval, refreshSecretRedactor)
	return handler, log, func() string { return settings.ServerPublicURL.Get(set) }, nil
}
