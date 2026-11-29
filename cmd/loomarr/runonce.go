package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/loomarr/loomarr/internal/app"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/platform/config"
	"github.com/loomarr/loomarr/internal/platform/diagnostics"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/playout/landiscovery"
)

// generationStore holds a generation's open store, nil when it runs without one. Close is safe to
// call twice: the database cutover closes the store early and the generation's deferred close then
// does nothing.
type generationStore struct {
	st store.Store
}

func (g *generationStore) Close() error {
	if g.st == nil {
		return nil
	}
	closing := g.st
	g.st = nil
	return closing.Close()
}

// serveResult is how a served generation ended when no server error ended it: restart is set when
// the operator asked for one, and databaseMigrationDSN when that restart carries a cutover.
type serveResult struct {
	restart              bool
	databaseMigrationDSN string
}

// runOnce is one generation: build everything, serve, tear it all down. It returns true
// when the operator asked for a restart, so run() can build the next generation. A
// failed database migration records the concise error the next generation exposes.
//
// The returned bool and error are deliberately separate: "the operator restarted us" is
// not a failure, and collapsing it into an error would make a normal action look like one
// in the logs.
func runOnce(log *slog.Logger, level *slog.LevelVar, generation int, databaseMigration *databaseMigrationState, startup *diagnostics.Startup) (restart bool, err error) {
	cfg, err := loadConfig(startup)
	if err != nil {
		return false, err
	}
	// LLM_PROVIDER (llm.provider) is a registry setting validated at settings
	// boot (an invalid enum fails there, config-design §3) — no separate check here.
	level.Set(logLevel(cfg.LogLevel))
	log.Info("loomarr starting", "listen", cfg.ListenAddr, "log_level", cfg.LogLevel, "generation", generation)

	live, err := openStore(log, cfg, startup, databaseMigration.fallbackSQLiteURL != "")
	if err != nil {
		return databaseMigration.failGeneration("open first PostgreSQL generation", err)
	}
	databaseMigration.checkCutoverTarget(live.st)
	// Closed on EVERY exit from this generation, including a restart — the next
	// generation opens its own handle, and a leaked one would hold the SQLite file
	// (and, on a migration, the database it just moved off).
	defer func() { _ = live.Close() }()

	// Background work (reconciler, sweeps, worker pools) runs under rootCtx;
	// shutdown cancels it alongside the HTTP drain.
	rootCtx, cancelRoot := context.WithCancel(context.Background())
	defer cancelRoot()

	warnUnsafeSettings(log, cfg)

	// One channel serializes every operator-owned generation transition. Keeping restart
	// and migration on separate channels would let two simultaneous clicks both be
	// accepted while select arbitrarily discarded one. Buffered so the winning handler
	// can respond before this loop begins its drain (§7).
	lifecycle := newLifecycleRequester()

	application, err := buildApplication(rootCtx, live.st, log, cfg, startup, databaseMigration.lastError, lifecycle)
	if err != nil {
		reportStartup(startup)
		return databaseMigration.failGeneration("build first PostgreSQL generation", err)
	}
	// From this point onward, process lifecycle messages belong to this generation's retained
	// diagnostic timeline as well as stdout. Pre-store/open failures necessarily remain stdout-only.
	log = application.Logger()
	// A FRESH server per generation. http.Server is single-use by design — Shutdown sets
	// `inShutdown` and never clears it, so a reused one would refuse to serve (§9.2).
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           application.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	listener, err := listen(cfg.ListenAddr, startup, cancelRoot, application)
	if err != nil {
		return databaseMigration.failGeneration("listen for first PostgreSQL generation", err)
	}
	defer func() { _ = listener.Close() }()
	stopAdvertising := advertiseOnLAN(log, listener.Addr(), application.ServerPublicURL)
	defer stopAdvertising()
	// A fully built generation with an acquired listener is the cutover's final commit.
	// Future, unrelated runtime failures must not roll back a live PostgreSQL install.
	databaseMigration.fallbackSQLiteURL = ""

	result, err := serveGeneration(log, srv, listener, lifecycle, cancelRoot, application)
	if err != nil {
		return false, err
	}
	return endGeneration(log, cfg, databaseMigration, live, result, srv, cancelRoot, application)
}

// loadConfig reads the configuration and records the data directory. A failure marks the
// configuration check failed, skips the rest and prints the startup report.
func loadConfig(startup *diagnostics.Startup) (*config.Config, error) {
	fail := func(detail string, err error) (*config.Config, error) {
		startup.Complete(diagnostics.StartupCheckConfiguration, diagnostics.StartupFailed, detail, "", "")
		startup.CompletePending(diagnostics.StartupSkipped, "configuration unavailable")
		reportStartup(startup)
		return nil, err
	}
	cfg, err := config.Load()
	if err != nil {
		return fail("configuration is invalid", err)
	}
	// The data directory is decided on the first boot and recorded; every later boot reads it back.
	if err := cfg.PersistDataDir(); err != nil {
		return fail("data directory cannot be recorded", err)
	}
	startup.Complete(diagnostics.StartupCheckConfiguration, diagnostics.StartupPassed, "valid", "", "")
	return cfg, nil
}

// openStore opens the store (§5): backend chosen by DATABASE_URL scheme, migrations run on startup
// when AUTO_MIGRATE. Without a DATABASE_URL, or when the open fails, the generation runs without a
// store and the startup check says why (/readyz reports it). The one error it returns is an open
// failure while a first PostgreSQL generation is on trial, which the caller rolls back.
func openStore(log *slog.Logger, cfg *config.Config, startup *diagnostics.Startup, onTrial bool) (*generationStore, error) {
	if cfg.DatabaseURL == "" {
		log.Warn("no DATABASE_URL set — running without a store (not ready)")
		startup.Complete(diagnostics.StartupCheckDatabase, diagnostics.StartupFailed,
			"no store configured", "/settings/system/database", "")
		return &generationStore{}, nil
	}
	st, err := records.Open(context.Background(), cfg.DatabaseURL, cfg.AutoMigrate)
	if err != nil {
		if onTrial {
			return nil, err
		}
		startup.Complete(diagnostics.StartupCheckDatabase, diagnostics.StartupFailed,
			"database open or migration failed", "/settings/system/database", "")
		log.Error("database unavailable; serving blocked startup report", "err", err)
		return &generationStore{}, nil
	}
	startup.Complete(diagnostics.StartupCheckDatabase, diagnostics.StartupPassed,
		string(store.DialectOf(st))+" ready", "", "")
	log.Info("store opened", "auto_migrate", cfg.AutoMigrate)
	return &generationStore{st: st}, nil
}

// checkCutoverTarget ends a PostgreSQL trial whose bootstrap did not select PostgreSQL, recording
// why the install is still on SQLite.
func (s *databaseMigrationState) checkCutoverTarget(st store.Store) {
	if s.fallbackSQLiteURL != "" && !store.IsMigrationTarget(store.DialectOf(st)) {
		s.lastError = "database migration verified, but bootstrap did not select PostgreSQL; still running on SQLite"
		s.fallbackSQLiteURL = ""
	}
}

// warnUnsafeSettings logs, on every start, the settings an operator should not forget about.
func warnUnsafeSettings(log *slog.Logger, cfg *config.Config) {
	// A credential-free sign-in is worth shouting about on EVERY start, not once in a
	// changelog: the failure mode is an operator who turned it on months ago for a dev
	// session and never took it off (§11).
	if cfg.DevLogin {
		log.Warn("LOOMARR_DEV_LOGIN is set — POST /v1/auth/dev-login grants an admin session with NO credential. Never set this on an install you care about.")
	}
	// Same reasoning as dev-login: a profiling surface exposing stack traces and memory, with
	// no auth in front of it, is worth shouting about on every start rather than once.
	if cfg.Pprof {
		log.Warn("LOOMARR_PPROF is set — /debug/pprof/* is exposed UNAUTHENTICATED. Development only; never leave this on.")
	}
	// Every grounding lookup goes to the stand-in instead of TMDB, so suggestions only ever see
	// the stand-in's catalogue. Right for a lane or demo backend, wrong anywhere else.
	if cfg.TMDBBaseURL != "" {
		log.Warn("LOOMARR_TMDB_BASE_URL is set — TMDB lookups go to a stand-in, not the public API. Development and demo only.",
			"url", cfg.TMDBBaseURL)
	}

	// /metrics is refused without a scrape token (§7, #1408). Say so once at boot, naming the
	// setting, so an operator whose Prometheus target just went `down` after an upgrade finds
	// the cause in the log rather than in a source read. The value is never logged.
	if cfg.MetricsToken == "" {
		log.Warn("LOOMARR_METRICS_TOKEN is not set — /metrics is refused (403) until it is. " +
			"Set LOOMARR_METRICS_TOKEN or LOOMARR_METRICS_TOKEN_FILE and send it as a bearer token from Prometheus.")
	}
}

// buildApplication builds the fully-wired API handler. This is the composition seam that the
// integration harness also calls, so tests exercise the REAL wiring (§21).
func buildApplication(
	rootCtx context.Context,
	st store.Store,
	log *slog.Logger,
	cfg *config.Config,
	startup *diagnostics.Startup,
	migrationError string,
	lifecycle *lifecycleRequester,
) (*app.Application, error) {
	return app.Build(rootCtx, st, log, app.Overrides{
		Startup: startup,
		// The generated installation key lives beside the SQLite database (/data in the
		// container, the database's own directory on a bare-metal or dev install). A fixed
		// /data here made every non-container install fail to boot: `mkdir /data: permission
		// denied` before the server ever listened.
		DataDir:                 cfg.DataDir,
		DevLogin:                cfg.DevLogin,
		TunerPublishingDisabled: cfg.TunerPublishingDisabled(),
		Pprof:                   cfg.Pprof,
		CapacityProbe:           true,
		MetricsToken:            cfg.MetricsToken,
		DemoUsername:            cfg.DemoUsername,
		DemoPassword:            cfg.DemoPassword,
		TMDBBaseURL:             cfg.TMDBBaseURL,
		Restart:                 lifecycle.RequestRestart,
		DatabaseMigration:       lifecycle.RequestMigration,
		DatabaseMigrationError:  migrationError,
	})
}

// listen acquires the listener synchronously, completes the HTTP check and prints the startup
// report. For the first PostgreSQL generation this is the final cutover check: a bind failure must
// restore SQLite rather than clear fallback before ListenAndServe reports the error asynchronously.
func listen(addr string, startup *diagnostics.Startup, cancelRoot func(), application builtGeneration) (net.Listener, error) {
	listener, err := acquireListener(addr, func() error {
		return stopGeneration(cancelRoot, generationDrainBudget, nil, application)
	})
	if err != nil {
		startup.Complete(diagnostics.StartupCheckHTTP, diagnostics.StartupFailed,
			"listener could not start", "/settings/system/diagnostics", "")
		reportStartup(startup)
		return nil, err
	}
	startup.Complete(diagnostics.StartupCheckHTTP, diagnostics.StartupPassed,
		"listener is accepting connections", "", "")
	reportStartup(startup)
	return listener, nil
}

// advertiseOnLAN offers the server on the local network, by multicast advertisement and a
// container-safe broadcast responder. A failure of either is logged, never fatal. The returned
// function stops whatever started.
func advertiseOnLAN(log *slog.Logger, addr net.Addr, publicURL func() string) (stop func()) {
	var stops []func()
	hostname, hostnameErr := os.Hostname()
	if hostnameErr != nil {
		log.Warn("LAN discovery: host name unavailable", "err", hostnameErr)
		hostname = ""
	}
	if landiscovery.LocalOnlyURL(publicURL()) {
		// A loopback or link-local public URL (an isolated dev lane's localhost) reaches nothing
		// from a phone or TV, so this server does not offer itself on the network (#1892).
		log.Info("LAN discovery: off, the public URL is reachable only from this machine")
	} else if advertisement, advertiseErr := landiscovery.Start(addr, hostname); advertiseErr != nil {
		// Discovery failure cannot make the HTTP service unready. The TV reports the missing
		// automatic path and retains manual address recovery when multicast is unavailable.
		log.Warn("LAN discovery: advertisement unavailable", "err", advertiseErr)
	} else {
		stops = append(stops, func() { advertisement.Shutdown() })
		log.Info("LAN discovery: advertising Loomarr", "service", landiscovery.ServiceType)
	}
	if responder, respondErr := landiscovery.StartBroadcast(hostname, publicURL); respondErr != nil {
		log.Warn("LAN discovery: container-safe responder unavailable", "err", respondErr)
	} else {
		stops = append(stops, func() { responder.Shutdown() })
		log.Info("LAN discovery: listening for container-safe requests", "udp_port", landiscovery.BroadcastPort)
	}
	return func() {
		for i := len(stops) - 1; i >= 0; i-- {
			stops[i]()
		}
	}
}

// serveGeneration serves until a signal, a restart or migration request, or a server error. A
// server error stops the generation here and is returned; otherwise the caller drains it.
func serveGeneration(
	log *slog.Logger,
	srv *http.Server,
	listener net.Listener,
	lifecycle *lifecycleRequester,
	cancelRoot func(),
	application builtGeneration,
) (serveResult, error) {
	// Run the server; surface an accept error via this channel.
	serverErr := make(chan error, 1)
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	// Block until a signal, a restart request, or a server error.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	// ⚠ Stop trapping signals BEFORE the generation drains and the next one starts.
	// NotifyContext keeps the handler registered until stop() runs, and a handler left
	// registered lets the old generation's context swallow the Ctrl-C an operator uses on
	// the new one.
	defer stop()

	var result serveResult
	select {
	case err := <-serverErr:
		// The accept loop died under a running generation: end its workers and run its stops
		// rather than leave them to a process exit that closes the store beneath them.
		if stopErr := stopGeneration(cancelRoot, generationDrainBudget, srv.Shutdown, application); stopErr != nil {
			log.Warn("generation did not stop cleanly after a serve error", "err", stopErr)
		}
		return serveResult{}, err
	case request := <-lifecycle.requests:
		result.restart = true
		result.databaseMigrationDSN = request.databaseMigrationDSN
		if result.databaseMigrationDSN == "" {
			log.Info("restart requested")
		} else {
			log.Info("database migration requested")
		}
	case <-ctx.Done():
		log.Info("shutdown signal received")
	}
	return result, nil
}

// endGeneration drains a served generation and, when a database migration was requested, performs
// the cutover. It returns what runOnce returns.
func endGeneration(
	log *slog.Logger,
	cfg *config.Config,
	databaseMigration *databaseMigrationState,
	live *generationStore,
	result serveResult,
	srv *http.Server,
	cancelRoot func(),
	application builtGeneration,
) (restart bool, err error) {
	// Graceful drain. End generation-owned work and long-lived SSE streams before draining HTTP.
	// Request contexts are independent, so the accepted migration response can still finish.
	drainErr := stopGeneration(cancelRoot, generationDrainBudget, srv.Shutdown, application)
	if drainErr != nil {
		// A drain that timed out is worth reporting, but on a restart it must not abort
		// the loop: the generation is finished either way, and refusing to come back up
		// because a client held a connection open is the outage this feature prevents.
		if result.databaseMigrationDSN != "" {
			msg := conciseDatabaseMigrationError(fmt.Errorf("drain SQLite generation: %w", drainErr))
			log.Error("database migration could not start; restarting on SQLite", "err", msg)
			databaseMigration.lastError = msg
			return true, nil
		}
		if !result.restart {
			return false, drainErr
		}
		log.Warn("drain did not finish cleanly before restart", "err", drainErr)
	}
	if result.databaseMigrationDSN != "" {
		if err := performDatabaseCutover(
			context.Background(),
			live.Close,
			func(ctx context.Context) error {
				return migrateDatabase(ctx, cfg.DatabaseURL, result.databaseMigrationDSN)
			},
		); err != nil {
			msg := conciseDatabaseMigrationError(err)
			log.Error("database migration failed; restarting on SQLite", "err", msg)
			databaseMigration.lastError = msg
			return true, nil
		}
		databaseMigration.lastError = ""
		databaseMigration.fallbackSQLiteURL = cfg.DatabaseURL
		log.Info("database migration verified; restarting on Postgres")
		return true, nil
	}
	if result.restart {
		databaseMigration.lastError = ""
		return true, nil
	}
	log.Info("loomarr stopped cleanly")
	return false, nil
}

// reportStartup prints the startup table when stdout is a terminal.
func reportStartup(startup *diagnostics.Startup) {
	printStartupReport(os.Stdout, startup.Snapshot(), stdoutInteractive(), terminalWidth(), os.Getenv("NO_COLOR") == "")
}
