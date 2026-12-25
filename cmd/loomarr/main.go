// Command loomarr is the single-binary media-channel builder (design §2, §21).
// It wires config, structured logging, and the application generation loop (internal/app):
// an HTTP server exposing /healthz and /readyz with graceful shutdown and in-place restart.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loomarr/loomarr/internal/app"
	"github.com/loomarr/loomarr/internal/platform/buildinfo"
	"github.com/loomarr/loomarr/internal/platform/config"
	"github.com/loomarr/loomarr/internal/platform/diagnostics"
	"github.com/loomarr/loomarr/internal/platform/store"
)

func main() {
	if err := dispatch(os.Args[1:]); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// dispatch routes the command line. With no arguments — the ENTRYPOINT case — it boots
// the server, so the shipped image's behaviour is unchanged.
//
// ⚠ main() must not ignore os.Args: if every argument booted a server, compose.yaml's
// `/loomarr healthcheck` would start a second full instance that fails to bind the port and
// exits non-zero every 30 seconds. The unknown-subcommand error below is what keeps this
// honest — a typo fails visibly instead of quietly starting something.
func dispatch(args []string) error {
	if len(args) == 0 {
		return run()
	}
	switch args[0] {
	case "healthcheck":
		return runHealthcheck()
	case "pair":
		return runPair(args[1:], os.Stdout, os.Stderr)
	default:
		return fmt.Errorf("%w: %q", errUnknownSubcommand, args[0])
	}
}

// run boots Loomarr and keeps booting it until a generation exits for a reason other
// than "restart" (§9.2).
//
// ⚠ **The loop IS the restart mechanism.** Loomarr never re-execs and never exits to be
// restarted by something else: `syscall.Exec` is a stub on Windows (compiles, fails at
// runtime), and exiting assumes a supervisor that `make dev-be` and any bare binary do
// not have. Rebuilding in place works identically on both platforms and cannot strand an
// operator with a dead service.
//
// Only work that must NOT re-run belongs out here. Everything a generation owns — config,
// store, background context, handler, HTTP server — is constructed inside runOnce and torn
// down before the next pass, because a value carried across generations is a value still
// pointing at the closed resources of the last one.
func run() error {
	processStarted := time.Now()
	// Logging is hoisted above the loop deliberately: slog.SetDefault mutates process
	// state, and re-running it per generation would be the exact package-level-mutation
	// hazard §9.2 warns about. The level is a LevelVar each generation sets from its own
	// config, so LOG_LEVEL applies on restart like every other boot key (config-design §3).
	level := new(slog.LevelVar)
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	databaseMigration := &databaseMigrationState{bootstrapDir: config.ConventionalDataDir}
	for generation := 1; ; generation++ {
		startup := newGenerationHealth(processStarted, generation)
		restart, err := runOnce(log, level, generation, databaseMigration, startup)
		if err != nil {
			return err
		}
		if !restart {
			return nil
		}
		log.Info("restarting in place", "next_generation", generation+1)
	}
}

func newGenerationHealth(processStarted time.Time, generation int) *diagnostics.Startup {
	return diagnostics.NewStartup(processStarted, generation, buildinfo.Get().Version, []diagnostics.StartupCheck{
		{Key: diagnostics.StartupCheckConfiguration, Label: "Configuration", Required: true},
		{Key: diagnostics.StartupCheckDatabase, Label: "Database and migrations", Required: true,
			Mode: diagnostics.HealthCheckContinuous, FreshFor: 3 * time.Minute,
			RemediationRoute: "/settings/system/database"},
		{Key: diagnostics.StartupCheckGeneratedSecrets, Label: "Generated secrets", Required: true},
		{Key: diagnostics.StartupCheckImageWorker, Label: "Image worker certification", Required: true},
		{Key: diagnostics.StartupCheckHTTP, Label: "HTTP assembly and listener", Required: true},
		{Key: diagnostics.StartupCheckMediaServer, Label: "Media server", Required: false,
			Mode: diagnostics.HealthCheckContinuous, FreshFor: 3 * time.Minute,
			RemediationRoute: "/settings/connections"},
		{Key: diagnostics.StartupCheckTunarr, Label: "Tunarr", Required: false,
			Mode: diagnostics.HealthCheckContinuous, FreshFor: 3 * time.Minute,
			RemediationRoute: "/settings/connections"},
		{Key: diagnostics.StartupCheckRequester, Label: "Requester", Required: false,
			Mode: diagnostics.HealthCheckContinuous, FreshFor: 3 * time.Minute,
			RemediationRoute: "/settings/connections"},
		{Key: diagnostics.StartupCheckLLM, Label: "AI provider", Required: false,
			Mode: diagnostics.HealthCheckContinuous, FreshFor: 3 * time.Minute,
			RemediationRoute: "/settings/ai"},
		{Key: diagnostics.StartupCheckTMDB, Label: "TMDB", Required: false,
			Mode: diagnostics.HealthCheckContinuous, FreshFor: 3 * time.Minute,
			RemediationRoute: "/settings/connections"},
		{Key: diagnostics.StartupCheckPublicURL, Label: "Public address", Required: false,
			Mode: diagnostics.HealthCheckContinuous, FreshFor: 3 * time.Minute,
			RemediationRoute: "/settings/system/playback"},
		// The capacity probe's HDR tone-map self-check (#1512 G11). Observed at boot and once more
		// when the host has settled, then not again, so it never goes stale.
		{Key: diagnostics.StartupCheckPlayoutTonemap, Label: "HDR tone mapping", Required: false,
			Mode: diagnostics.HealthCheckContinuous, RemediationRoute: "/settings/system/playback"},
		// Tasks waiting more than twice their own interval for a worker (#2721).
		{Key: diagnostics.StartupCheckScheduledTasks, Label: "Scheduled tasks", Required: false,
			Mode: diagnostics.HealthCheckContinuous, FreshFor: 3 * time.Minute,
			RemediationRoute: "/settings/system/tasks"},
	}, time.Now)
}

// generationUnwindBudget is how long a generation's workers have to unwind before Application.Shutdown
// gives them its extra, bounded wait.
const generationUnwindBudget = 15 * time.Second

// generationFinalizeBudget is the whole of one generation's finalize: the workers' unwind, then the
// tail Application.Shutdown keeps for a late worker and for the stops on their shared budget.
// Shutdown returns only after its stops have finished, so nothing that follows (a restart's next
// generation, the store close, the database cutover) runs beside the old generation's teardown.
const generationFinalizeBudget = generationUnwindBudget + app.ShutdownTail

// generationDrainBudget is how long quiescing and the HTTP drain share before finalize starts its own.
const generationDrainBudget = 15 * time.Second

// teardownBudget is the longest a generation's teardown can take from the stop signal to its last
// stop returning. It is the one place the arithmetic is written out; the compose stop_grace_period
// (docker/compose*.yaml, held to it by a test) and docs/design/deployment.md state its result:
//
//	quiesce and HTTP drain   generationDrainBudget     15s
//	workers unwind           generationUnwindBudget    15s
//	late wait for a stuck
//	  worker or quiescer     one stop budget           10s
//	stop phase               one stop budget           10s
//	  and its one grace      generationStopGrace        1s
//	                                                   51s
//
// Docker SIGKILLs a container whose stop_grace_period runs out, which would cut a teardown short
// beside the store it is closing, so the period must be at least this.
const teardownBudget = generationDrainBudget + generationFinalizeBudget

// builtGeneration is the part of app.Application that ends a generation.
type builtGeneration interface {
	Quiesce(context.Context) error
	Shutdown(context.Context) error
}

// stopGeneration ends a generation Build has started: it cancels the generation's root context,
// then quiesces, drains HTTP (nil when no server was started) and finalizes on a live budget of its
// own. It is the one teardown for the operator's stop and restart, a listener that could not be
// acquired, and a serve error, so no exit leaves a built generation's workers running or its
// registered stops unrun under a store that is about to close.
func stopGeneration(cancelRoot func(), drainBudget time.Duration, drainHTTP func(context.Context) error, generation builtGeneration) error {
	ctx, cancel := context.WithTimeout(context.Background(), drainBudget)
	defer cancel()
	cancelRoot()
	if drainHTTP == nil {
		drainHTTP = func(context.Context) error { return nil }
	}
	return drainGeneration(ctx, generationFinalizeBudget, drainHTTP, generation.Quiesce, generation.Shutdown)
}

// acquireListener binds addr. When it cannot, the generation Build already started is shut down
// through abandon before the failure is returned, so a failed bind does not strand workers; a
// failure of the shutdown itself is reported beside the bind error, which stays first.
func acquireListener(addr string, abandon func() error) (net.Listener, error) {
	listener, err := net.Listen("tcp", addr)
	if err == nil {
		return listener, nil
	}
	if abandonErr := abandon(); abandonErr != nil {
		return nil, errors.Join(err, fmt.Errorf("shut down the unserved generation: %w", abandonErr))
	}
	return nil, err
}

// drainGeneration quiesces the generation and drains HTTP within ctx, then finalizes it on a budget
// of its own: a client holding a response open to the drain deadline must not leave the workers no
// time to unwind before the resources under them stop.
func drainGeneration(
	ctx context.Context,
	finalizeBudget time.Duration,
	drainHTTP func(context.Context) error,
	quiesce func(context.Context) error,
	finalize func(context.Context) error,
) error {
	var quiesceErr error
	if quiesce != nil {
		quiesceErr = quiesce(ctx)
	}
	httpErr := drainHTTP(ctx)
	finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finalizeBudget)
	defer cancel()
	return errors.Join(quiesceErr, httpErr, finalize(finalizeCtx))
}

type databaseMigrationState struct {
	lastError         string
	fallbackSQLiteURL string
	bootstrapDir      string
}

// failGeneration ends a generation that could not start. While a first PostgreSQL generation is on
// trial it restores the SQLite bootstrap and asks for a restart; otherwise it returns cause.
func (s *databaseMigrationState) failGeneration(stage string, cause error) (restart bool, err error) {
	if s.fallbackSQLiteURL == "" {
		return false, cause
	}
	if restoreErr := s.restoreSQLite(fmt.Errorf("%s: %w", stage, cause)); restoreErr != nil {
		return false, restoreErr
	}
	return true, nil
}

func (s *databaseMigrationState) restoreSQLite(cause error) error {
	if err := config.UpdateBootstrapFile(s.bootstrapDir, map[string]string{
		"DATABASE_URL": s.fallbackSQLiteURL,
	}); err != nil {
		return fmt.Errorf("%v; restore SQLite bootstrap: %w", cause, err)
	}
	s.lastError = conciseDatabaseMigrationError(cause)
	s.fallbackSQLiteURL = ""
	return nil
}

// performDatabaseCutover is the offline safety boundary. The live store must close
// successfully before a structurally read-only source is reopened for the bounded copy.
func performDatabaseCutover(
	parent context.Context,
	closeLive func() error,
	migrate func(context.Context) error,
) error {
	if err := closeLive(); err != nil {
		return fmt.Errorf("close SQLite generation: %w", err)
	}
	return runDatabaseMigrationWithTimeout(parent, databaseMigrationTimeout, migrate)
}

var errLifecycleTransitionAlreadyRequested = errors.New("a restart or database migration is already requested")

var errDatabaseURLPinned = errors.New("DATABASE_URL is pinned by the environment")

const databaseMigrationTimeout = 30 * time.Minute

type lifecycleRequest struct {
	databaseMigrationDSN string
}

// lifecycleRequester is a generation-long admission gate, not merely a channel buffer.
// Receiving the winning request must not free capacity for a handler already in flight
// to enqueue another transition that this generation will silently discard.
type lifecycleRequester struct {
	mu       sync.Mutex
	claimed  bool
	requests chan lifecycleRequest
}

func newLifecycleRequester() *lifecycleRequester {
	return &lifecycleRequester{requests: make(chan lifecycleRequest, 1)}
}

func (l *lifecycleRequester) RequestRestart() {
	_ = l.request(lifecycleRequest{})
}

func (l *lifecycleRequester) RequestMigration(dsn string) error {
	return l.request(lifecycleRequest{databaseMigrationDSN: dsn})
}

func (l *lifecycleRequester) request(req lifecycleRequest) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.claimed {
		return errLifecycleTransitionAlreadyRequested
	}
	l.claimed = true
	l.requests <- req
	return nil
}

// migrateDatabase delegates the structurally read-only source copy and verification to
// store, and only then commits the new bootstrap URL.
func migrateDatabase(ctx context.Context, sourceURL, targetURL string) error {
	// The handler checked this before enqueueing, but authority can change while the
	// response drains. Re-check at the process-owned commit point before touching either DB.
	if config.PinnedByEnv("DATABASE_URL") {
		return errDatabaseURLPinned
	}
	return migrateThenPersistDatabaseURL(
		func() error {
			_, err := store.MigrateToPostgres(ctx, sourceURL, targetURL, nil)
			return err
		},
		func() error {
			return config.UpdateBootstrapFile(
				config.ConventionalDataDir,
				map[string]string{"DATABASE_URL": targetURL},
			)
		},
	)
}

func runDatabaseMigrationWithTimeout(
	parent context.Context,
	timeout time.Duration,
	migrate func(context.Context) error,
) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	return migrate(ctx)
}

// migrateThenPersistDatabaseURL is the commit point: a failed copy or parity check
// must never change which database the next generation opens.
func migrateThenPersistDatabaseURL(migrate, persist func() error) error {
	if err := migrate(); err != nil {
		return fmt.Errorf("copy and verify database: %w", err)
	}
	if err := persist(); err != nil {
		return fmt.Errorf("persist DATABASE_URL: %w", err)
	}
	return nil
}

func conciseDatabaseMigrationError(err error) string {
	const maxLen = 240
	msg := strings.Join(strings.Fields(err.Error()), " ")
	runes := []rune(msg)
	if len(runes) > maxLen {
		msg = string(runes[:maxLen-1]) + "…"
	}
	return msg
}

// logLevel parses LOG_LEVEL (§14, §17); an unknown name logs at info.
func logLevel(name string) slog.Level {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(name)); err != nil {
		return slog.LevelInfo
	}
	return lvl
}

func stdoutInteractive() bool {
	info, err := os.Stdout.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func terminalWidth() int {
	if width, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && width >= 40 && width <= 240 {
		return width
	}
	return 100
}

func printStartupReport(out io.Writer, report diagnostics.StartupReport, interactive bool, width int, color bool) {
	if !interactive || out == nil {
		return
	}
	_, _ = fmt.Fprintln(out, diagnostics.RenderStartupTable(report, diagnostics.StartupTableOptions{Width: width, Color: color}))
}
