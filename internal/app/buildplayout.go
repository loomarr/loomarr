package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"time"

	opsapi "github.com/loomarr/loomarr/internal/api/ops"
	playoutapi "github.com/loomarr/loomarr/internal/api/playout"
	"github.com/loomarr/loomarr/internal/channels"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/library/inventory"
	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/media/measure"
	"github.com/loomarr/loomarr/internal/platform/diagnostics"
	"github.com/loomarr/loomarr/internal/platform/events"
	"github.com/loomarr/loomarr/internal/platform/llm"
	"github.com/loomarr/loomarr/internal/platform/metrics"
	"github.com/loomarr/loomarr/internal/platform/settings"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/admission"
	"github.com/loomarr/loomarr/internal/playout/backendtransition"
	hostcapability "github.com/loomarr/loomarr/internal/playout/capability"
	"github.com/loomarr/loomarr/internal/playout/classprobe"
	playoutguide "github.com/loomarr/loomarr/internal/playout/guide"
	"github.com/loomarr/loomarr/internal/playout/hls"
	"github.com/loomarr/loomarr/internal/playout/livetvpublish"
	"github.com/loomarr/loomarr/internal/playout/resolve"
	"github.com/loomarr/loomarr/internal/playout/subtitles"
	"github.com/loomarr/loomarr/internal/playout/tunarr"
)

const playoutGPUIdentityTimeout = 250 * time.Millisecond

type playoutBuild struct {
	observer          playoutapi.PlayoutObserver
	capability        func() playout.Capacity
	service           playoutapi.Playout
	resolverService   playoutapi.PlayoutResolver
	guide             playoutapi.PlayoutGuide
	resolver          *resolve.Resolver
	host              *hostcapability.Host
	backendController *backendtransition.Controller
	setResidentVRAM   func(func(context.Context) (float64, string))
	// budget is the one admission ledger; filler's media work waits on it (playbackHeadroomFor).
	budget *admission.ResourceBudget
	// watched reports whether a viewer is fetching a channel (PackagerHLS.Watched); nil without the
	// channel packager.
	watched func() bool
}

type playoutDeps struct {
	rootCtx               context.Context
	store                 playoutStores
	invalidations         invalidationHandle
	settings              resolved
	owner                 *generationLifecycle
	captureResolver       func(*resolve.Resolver, *hostcapability.Host)
	secrets               *settings.Secrets
	readSecret            func(context.Context, settings.GeneratedSecret) (string, error)
	events                *events.Bus
	layout                cliplibrary.Layout
	channels              *channels.Engine
	liveTVConnector       *livetvpublish.LiveTVConnector
	backendView           backendtransition.CheckpointView
	resolveDesiredBackend func(context.Context) (string, error)
	// programmer is the SAME Tunarr adapter instance buildChannels built (not an override-aware
	// one: the Live TV URL fallback always reads the live tunarr.url setting — see liveTVURLsFor).
	programmer         tunarr.Adapter
	log                *slog.Logger
	processDiagnostics *diagnostics.ProcessManager
	storageGovernor    *storagegovernor.Governor
	metrics            *metrics.Recorder
	// capacityProbe starts the boot capacity probe (Overrides.CapacityProbe); startup receives its
	// tone-map self-check.
	capacityProbe bool
	startup       *diagnostics.Startup
	// initialMaxChannels and initialMeasuredCosts are Overrides' capacity without ffmpeg.
	initialMaxChannels   int
	initialMeasuredCosts *classprobe.MeasuredCosts
	// watermarks draws the channel's bug on programme items (#1512).
	watermarks *channelWatermarks
	// subtitleDecoder decodes the image subtitle tracks a channel burns in (#2088 step 8); nil
	// decodes nothing.
	subtitleDecoder playout.SubtitleStillDecoder
	// pods previews the break the resolver airs; nil airs the offline card.
	pods resolve.PodPreviewer
}

func buildPlayout(deps playoutDeps) (playoutBuild, error) {
	rootCtx, st, set := deps.rootCtx, deps.store, deps.settings
	owner, capturePlayoutResolver := deps.owner, deps.captureResolver
	readGeneratedSecret := deps.readSecret
	eventBus, fillerLayout := deps.events, deps.layout
	channelEngine, liveTVConnector := deps.channels, deps.liveTVConnector
	backendView, resolveDesiredBackend, log := deps.backendView, deps.resolveDesiredBackend, deps.log
	var playoutObserver playoutapi.PlayoutObserver
	var playoutSvc playoutapi.Playout
	var playoutResolverSvc playoutapi.PlayoutResolver
	var playoutGuideSvc playoutapi.PlayoutGuide
	var playoutRes *resolve.Resolver
	var playoutHost *hostcapability.Host
	var backendController *backendtransition.Controller
	var residentVRAM func(context.Context) (float64, string)
	// Internal playout (§9.1): Loomarr serves its own channels. Wired here because this is
	// where BOTH halves already exist — the engine that answers "what airs when" and the
	// Library that resolves an item to its file.
	// residentVRAM (declared at function scope above) is the late-bound hook to "how much GPU VRAM
	// a resident LLM holds right now" (§9.1 V49) — the real getter is assigned far below, after the
	// LLM wiring. The budget closure reads it through that pointer; nil ⇒ assume no contention.
	//
	// playoutBudget is the DYNAMIC admission budget: concurrent VIDEO transcodes this box can
	// sustain right now (§9.1 V49). Composed from three live sources, re-read on every admission:
	//   1. MEASURED capacity — what Detect's lazy encoder trial found this box sustains
	//      (playoutHost.MaxChannels). The source of truth for "how many encodes fit"; until the first
	//      trial completes, EffectiveCapacity deliberately permits one conservative transcode.
	//   2. OPERATOR SAFETY CAP — playout.max_channels, applied as a HARD CAP (min): an operator may
	//      only LOWER below the measurement (a safety throttle), never claim more than the hardware
	//      proved. 0/unset ⇒ no cap, use the measurement.
	//   3. VRAM SHADING — a resident LLM steals VRAM each hardware encode needs for its device
	//      context; the original black screen was an encoder that could not allocate under a
	//      resident model. So when a model is resident, shade the budget down by the encodes that
	//      VRAM can no longer host (~1 hardware encode per few GiB held). Reactive to the model
	//      loading/unloading, so headroom grows back when it evicts.
	effectivePlayoutCapacity := func(measured int) int {
		residentGiB := 0.0
		if residentVRAM != nil {
			residentGiB, _ = residentVRAM(rootCtx)
		}
		return admission.EffectiveCapacity(measured, settings.PlayoutMaxChannels.Get(set), residentGiB)
	}
	playoutBudget := func() int {
		measured := 0
		if playoutHost != nil {
			measured = playoutHost.MaxChannels() // published once by the lazy Detect trial
		}
		return effectivePlayoutCapacity(measured)
	}
	// The ResourceBudget (#1512 G5) is the one admission ledger for the channel packagers and the
	// prepared pool. Its facts are re-read per admission: the cgroup quota or CPU count, the CPU
	// allowance settings, and the measured capacity above (operator cap and VRAM shading included).
	resourceBudget := admission.NewResourceBudget(func() admission.BudgetFacts {
		hardware := playoutHost != nil && playoutHost.DetectReady() &&
			!encode.IsSoftware(playoutHost.PublishedEncoder())
		var costs *classprobe.MeasuredCosts
		if playoutHost != nil {
			enc := encode.Encoder(settings.PlayoutEncoder.Get(set))
			if enc == "" {
				enc = playoutHost.PublishedEncoder()
			}
			costs = playoutHost.CostsFor(enc)
		}
		facts := playoutBudgetFacts(
			admission.ReadHostCPU(os.DirFS("/"), runtime.NumCPU()), hardware, playoutBudget(), costs,
			effectivePlayoutCapacity, playout.TierFor(settings.PlayoutQualityTier.Get(set)),
			settings.PlayoutGPUCPUMillicores.Get(set), settings.PlayoutAppReserveMillicores.Get(set),
		)
		facts.ToneCurve = playoutHost.ToneCurve() // HDR capacity follows the operator's curve
		return facts
	}).WithLog(log)
	// The channel packager is built after the resolver it reads the schedule through.
	var packagedHLS *hls.PackagerHLS
	var watched func() bool
	// Host measurements live in playout.state_dir. The retired prepared library's setting is gone, so
	// its default home, <data dir>/prepared (the sibling of the default state directory), is the one
	// place left to reclaim; a custom layout finds nothing there.
	stateDir := settings.PlayoutStateDir.Get(set)
	legacyPrepared := filepath.Join(filepath.Dir(filepath.Clean(stateDir)), "prepared")
	// The retired library is media nothing reads (decision 0040). Reclaim it once the generation
	// has built, off the critical path: an upgraded install can hold hundreds of GB there. Only what
	// that library wrote goes (#1563).
	owner.goBootPass(func(context.Context) {
		got, err := playout.ReclaimRetiredPrepared(legacyPrepared)
		if got.Entries > 0 {
			log.Info("playout: removed the retired prepared-media library",
				"dir", legacyPrepared, "entries", got.Entries, "reclaimed_bytes", got.Bytes, "dir_removed", got.DirRemoved)
		}
		if err != nil {
			log.Warn("playout: could not remove all of the retired prepared-media library; delete what is left by hand",
				"dir", legacyPrepared, "err", err)
		}
	})
	ffmpegBin := settings.PlayoutFFmpegPath.Get(set)
	// Soft subtitles (#2088 decision 5): each text track is read once, at background priority, and
	// kept under the playout state directory so a restart doesn't read it again.
	subtitleReader := subtitles.NewExtractor(ffmpegBin, filepath.Join(stateDir, "subtitles"), log)
	// Image subtitles a channel burns in (#2088 step 8), gated by the bug's GPU overlay self-check
	// and blended by its kernel. The image worker decodes the track (docs/design/images.md); without
	// a decoder nothing is looked up and programmes air without their image tracks. The preparer is
	// generation-owned, so Shutdown joins a preparation in flight.
	var burns *resolve.SubtitleBurns
	if burnDir, err := filepath.Abs(filepath.Join(stateDir, "subtitle-burn")); err == nil && deps.watermarks != nil {
		decoder := deps.subtitleDecoder
		burns = resolve.NewSubtitleBurns(resolve.SubtitleBurnsConfig{
			Dir: burnDir, Prepare: playout.FFmpegBurnInWith(ffmpegBin, deps.processDiagnostics, decoder),
			Decodes: playout.SubtitleDecoderAvailable(decoder),
			Works:   deps.watermarks.OverlayWorks, Kernel: deps.watermarks.BlendKernel,
			Go: owner.goOnDemand, Log: log,
		})
	}
	// The read side (§9.1): what airs when, for the XMLTV guide, the grid and the stored upcoming
	// airings. It reads the same accepted cycle the resolver airs.
	playoutGuide := playoutguide.New(playoutguide.Config{
		Engine: channelEngine,
		// The arranged-cycle cache's channel read (playout/guide's cyclecache.go): the guide
		// re-arranges every channel on every poll, which profiled as 53% of the request's CPU.
		// GUIDE PATHS ONLY — AiringNow stays on the live computation, so a cache bug degrades a
		// grid rather than a broadcast.
		Channels: st.channels,
		// The store, narrowed to GetTitle — the grid's provenance line reads acquisition
		// state and must not be able to change it.
		Titles:    st.titles,
		ItemFacts: st.itemFacts,
		Now:       time.Now,
		Log:       log,
	})
	// What this host can encode: detection, its evidence and the class probe. The budget above reads
	// it and the resolver plays through it.
	playoutHost = hostcapability.New(hostcapability.Config{
		// The capacity probe's tone-map self-check reports to Current Health.
		OnTonemap: func(check classprobe.TonemapCheck) {
			if obs, ok := hostcapability.TonemapObservation(check); ok {
				deps.startup.Observe(diagnostics.StartupCheckPlayoutTonemap, obs)
			}
		},
		InitialMaxChannels:   deps.initialMaxChannels,
		InitialMeasuredCosts: deps.initialMeasuredCosts,
		GoDetect:             owner.goOnDemand,
		Tier:                 func() string { return settings.PlayoutQualityTier.Get(set) },
		Encoder:              func() string { return settings.PlayoutEncoder.Get(set) },
		// The operator's HDR curve: the probe measures it and the budget prices HDR by it.
		ToneCurve: func() string { return settings.PlayoutToneCurve.Get(set) },
		// The capability probe runs lazily on the first program that needs it, when
		// playout.encoder is unset — so a box with a working GPU uses it instead of
		// silently falling back to software.
		FFmpegPath:     func() string { return settings.PlayoutFFmpegPath.Get(set) },
		CapabilityRoot: func() string { return stateDir },
		// GPU name for the encoder chooser's vendor-native hint (Detect). Read via the LLM
		// package's thin nvidia-smi wrapper — the same GPU signal the rest of the app probes —
		// so playout picks NVENC on an NVIDIA card rather than young cross-vendor Vulkan. Called
		// once, lazily, inside the memoised capability probe; "" (unknown GPU) is a fine default.
		// Bound the external identity command because this cheap check can run on the first tune.
		GPUName: func() string {
			ctx, cancel := context.WithTimeout(rootCtx, playoutGPUIdentityTimeout)
			defer cancel()
			return llm.GPUName(ctx)
		},
		ProcessDiagnostics: deps.processDiagnostics,
		Log:                log,
	})
	playoutRes = resolve.New(resolve.Config{
		// Loomarr measures each source itself, once per revision, so playout never asks the media
		// server or re-probes a file at airtime (beta.8 G7). Sources are read directly through the
		// path map, never through Emby.
		Analyses:      st.analyses,
		MeasureTools:  measure.DefaultTools(ffmpegBin, playout.FFprobeBeside(ffmpegBin)),
		Subtitles:     st.subtitles,
		SubtitleCues:  subtitleReader,
		SubtitleBurns: burns,
		Engine:        channelEngine, Now: time.Now,
		Metrics:  deps.metrics,
		Encoders: playoutHost,
		// The store, narrowed to the one write the resolver legitimately makes: counting
		// a filler clip as having aired (V28).
		ClipPlays: st.clipPlays,
		// Airing history (§5, programming-design §3.1): the same store, narrowed to the one
		// write. Recording what actually aired is what lets placement prefer titles that
		// have NOT been on recently — memory the scheduler has no other source for.
		Airings: st.airings,
		// The accepted cycle and each channel's audio, subtitle and codec policy.
		Channels: st.channels,
		// The store, narrowed to the single derived-column write ComputeChannelCodec makes
		// (§9.1 V50): persist the majority broadcast codec measured from the channel's content.
		Codecs: st.codecs,
		// The Library's tracks for a file the scanner read: audio selection's first answer.
		LibraryAudio: st.audio,
		LibraryFile:  st.files,
		LibraryVideo: st.video,
		// FillerDir belongs to the immutable generation layout. Changing storage roots
		// is applied only after the generation drains and rebuilds (§10).
		FillerDir: fillerLayout.ClipDir(),
		// Breaks air from the same pod assembler the engine fills them with.
		Pods: deps.pods,
		// Preferred audio language (§9.1), read live so a Settings change applies to the
		// next programme rather than the next restart. The prober derives ffprobe from the
		// ffmpeg path — the two ship together, so an operator who moved one moved both.
		AudioLanguage: func() string { return settings.PlayoutAudioLanguage.Get(set) },
		Inventory:     inventory.New(st.inventory),
		ProbeSource:   playout.FFprobeSourceNextTo(settings.PlayoutFFmpegPath.Get(set), deps.processDiagnostics),
		ProbeTracks:   playout.FFprobeTracksNextTo(settings.PlayoutFFmpegPath.Get(set), deps.processDiagnostics),
		ProbeFormat:   playout.FFprobeFormatNextTo(settings.PlayoutFFmpegPath.Get(set), deps.processDiagnostics),
		Log:           log,
	})
	// Each committed reconcile of an internal-playout channel stores its next two days from the
	// guide's own walk, so a title's next airing is one indexed read (#4476).
	engineHooks := channels.PlayoutHooks{Upcoming: upcomingIndex{guide: playoutGuide, store: st.upcoming, log: log}}
	// One measurement worker, tied to the app's lifetime.
	owner.goRun(playoutRes.RunMeasurer)
	owner.goRun(subtitleReader.Run)
	if burns != nil {
		owner.goRun(burns.Run)
	}
	playoutResolverSvc = playoutRes

	// Broadcast-codec backfill (§9.1 V50), run on EVERY boot. The migration defaults every
	// existing channel to h264 — a data migration runs in the store with no library access, so
	// it cannot probe. Channels bound after V50 get their codec at bind; the ones that predate
	// it would otherwise stay h264 (and needlessly transcode an HEVC library down) until their
	// next re-curation. Each boot this pass recomputes every channel's codec, off the boot path.
	//
	// Async and best-effort: channels still play (as h264) while it runs, so a slow or
	// failing probe delays convergence, never startup. Idempotent — ComputeChannelCodec
	// writes the measured majority every time — so there is no "already backfilled" marker,
	// and every boot repeats the (bounded) lineup probes.
	if st.channels != nil {
		// After Build: it reads the channel engine.
		owner.goBootPass(func(ctx context.Context) {
			chans, lerr := st.channels.ListChannels(ctx)
			if lerr != nil {
				log.Warn("playout: broadcast-codec backfill skipped (channel list failed)", "err", lerr)
				return
			}
			for _, ch := range chans {
				if ctx.Err() != nil {
					return // shutting down mid-backfill
				}
				if _, cerr := playoutRes.ComputeChannelCodec(ctx, ch.ID); cerr != nil {
					log.Debug("playout: broadcast-codec backfill for a channel failed",
						"channel", ch.ID, "err", cerr)
				}
			}
			log.Info("playout: broadcast-codec backfill complete", "channels", len(chans))
		})
	}

	resourceBudget.WithMemoryGate(encodeMemoryGate(
		admission.HostMemAvailable,
		func() int { return settings.PlayoutMemoryReserveMb.Get(set) },
		func() int { return settings.PlayoutEncodeMemoryMb.Get(set) },
		playoutHost.EncodeHostBytes,
	))

	// The capacity probe (#1512 G5/G11) runs at boot, off the critical path: until it publishes, the
	// budget keeps the whole-stream measurement. Its tone-map self-check reports to Current Health.
	if deps.capacityProbe {
		deps.startup.Complete(diagnostics.StartupCheckPlayoutTonemap, diagnostics.StartupSkipped,
			"checked by Current Health once the capacity probe finishes", "/settings/system/playback", "")
		// Background work: the probe yields to a viewer the moment a live transcode is admitted.
		owner.goRun(func(ctx context.Context) { playoutHost.ProbeCapacity(ctx, resourceBudget) })
	} else {
		deps.startup.Complete(diagnostics.StartupCheckPlayoutTonemap, diagnostics.StartupSkipped,
			"capacity probe disabled", "", "")
	}

	var lifecycleGate *playoutAdmissionGate
	// Every transport hop uses one durable eligibility decision, including SQLite's raw
	// playlist/program chain. Postgres additionally closes the process-wide listener gate
	// whenever notification continuity cannot be proved.
	backendView = backendtransition.NewDurableView(st.settings)
	durablePlayoutEligibility := func(ctx context.Context, channelID string) (bool, error) {
		return durableInternalTransportPlayable(ctx, st.channels, backendView, channelID)
	}
	if deps.invalidations != nil {
		lifecycleGate = &playoutAdmissionGate{}
	}
	// Live playout is the channel packager (#1512): one encoder per scheduled item,
	// stitched in-process into gapless fMP4 HLS for browsers and one continuous MPEG-TS per
	// media-server tuner. One packager per watched channel, admitted against the transcode
	// budget; viewers of a running channel join it.
	//
	// There is no boot warm-up of the output profile (the encoder evidence and four
	// `ffmpeg -filters` probes, ~0.2 s of the first tune after a restart): idle channels start no
	// FFmpeg, and those probes are FFmpeg runs.
	tonemap, gpuFilters := playout.TonemapperFor(settings.PlayoutFFmpegPath.Get(set)), playout.GPUFiltersFor(settings.PlayoutFFmpegPath.Get(set))
	// A packager starting or stopping is a structural change the dashboard sees at once over
	// the SSE bus (§8); GET /v1/playout/sessions stays the truth. The payload is the count. The hook
	// reads packagedHLS, which is assigned before anything can tune.
	onChange := func() {
		eventBus.Publish(events.Event{Type: "playout", Payload: opsapi.PlayoutEvent{Active: packagedHLS.ActiveCount()}})
	}
	if pk, perr := hls.NewPackagerHLS(resolve.PackagerSource{
		Res:     playoutRes,
		Tonemap: tonemap,
		GPU:     gpuFilters,
		// Filler loudness (#1512 G6), read live so a changed target applies at the next clip.
		TargetLUFS: func() string { return settings.FillerTargetLufs.Get(set) },
		Watermark:  deps.watermarks.For,
		Log:        log,
	}, settings.PlayoutFFmpegPath.Get(set), settings.PlayoutHLSDir.Get(set), hls.DefaultGrace, log,
		// One lease per running channel packager in the ResourceBudget ledger (#1520).
		hls.WithBudget(resourceBudget), hls.WithObserver(deps.metrics), hls.WithOnChange(onChange)); perr != nil {
		log.Warn("internal playout: channel packager unavailable — live playout disabled", "err", perr)
	} else {
		packagedHLS = pk
		// A committed internal Desired-cycle change retires the packager reading the previous
		// cycle; the next tune starts from the new wall-clock position. Peer Postgres replicas
		// receive the same cutover through durable invalidations.
		engineHooks.Invalidator = packagedHLS
		playoutObserver = packagedHLS
		watched = packagedHLS.Watched
		owner.addStop(func(context.Context) error {
			packagedHLS.Stop()
			return nil
		})
	}
	// Playout is built from the engine, so its collaborators bind after the engine exists.
	channelEngine.BindPlayout(engineHooks)
	origin := hls.NewOrigin(hls.OriginDependencies{
		Packager: packagedHLS,
		Available: func() bool {
			return lifecycleGate == nil || lifecycleGate.Available()
		},
		Eligible: durablePlayoutEligibility,
		Still:    hls.FFmpegStill(settings.PlayoutFFmpegPath.Get(set), deps.processDiagnostics),
		// A cold channel's still: one frame of the airing on now, decoded from its source (#1512).
		StillAiring: playoutRes.StillAiring,
		SourceStill: hls.FFmpegSourceStill(settings.PlayoutFFmpegPath.Get(set),
			playout.TonemapperFor(settings.PlayoutFFmpegPath.Get(set)), deps.processDiagnostics),
	})
	owner.addQuiesce(func(context.Context) error {
		origin.Quiesce()
		return nil
	})
	playoutSvc = origin

	// The durable backend checkpoint is initialized synchronously before any request can
	// observe its runtime gates. Initialize performs store I/O only; fleet and media-server
	// work is retried by settings writes and channel maintenance.
	backendURLs := func(ctx context.Context, target string) (tunarr.LiveTVURLs, error) {
		tok, err := readGeneratedSecret(ctx, settings.SecretPlayout)
		if err != nil {
			return tunarr.LiveTVURLs{}, fmt.Errorf("read playout token for backend publication: %w", err)
		}
		return liveTVURLsFor(deps.programmer, target, settings.ServerPublicURL.Get(set), tok, log), nil
	}
	builtBackendController, err := buildBackendTransition(rootCtx, backendTransitionDependencies{
		store: st.settings, fleet: channelEngine,
		publisher: &backendPublisher{connector: liveTVConnector, urls: backendURLs, log: log},
		cutover:   inheritedInternalCutover{channels: st.channels, playout: playoutSvc},
		desired:   resolveDesiredBackend,
	})
	if err != nil {
		return playoutBuild{}, err
	}
	backendController = builtBackendController
	if lifecycleGate != nil {
		lifecycle := &postgresPlayoutLifecycle{
			store: st.channels, handle: deps.invalidations, checkpoint: backendView, origin: origin, gate: lifecycleGate, log: log,
		}
		if err := lifecycle.Start(rootCtx, owner); err != nil {
			return playoutBuild{}, fmt.Errorf("start postgres playout lifecycle: %w", err)
		}
	}
	// The ladder inputs (tier/encoder) are called UNGUARDED by Profile, so leaving one
	// unset is a panic when a viewer tunes in. `Profile` is
	// invoked by the packager for each channel it starts. Build captures the concrete resolver
	// on the returned generation, which lets package tests assert the real wiring without
	// mutable package state crossing concurrent builds.
	capturePlayoutResolver(playoutRes, playoutHost)
	playoutGuideSvc = playoutGuide
	log.Info("internal playout registered",
		"ffmpeg", settings.PlayoutFFmpegPath.Get(set), "max_channels_cap", settings.PlayoutMaxChannels.Get(set))

	// server.public_url is the base a media client dials for HLS segments. Internal playout
	// is the default backend, and an unset public URL makes channels appear in the guide but
	// fail at tune time (playout.go returns 503). The first-run wizard requires this (#387),
	// but an env-only, restored-DB, or API-driven install bypasses the wizard entirely and
	// otherwise gets no signal until a viewer hits the dead channel. Warn at boot so the
	// operator sees it in the logs, not in a support ticket. (§9.1; beta-readiness D-4.)
	if internalPlayoutNeedsPublicURL(settings.ServerPublicURL.Get(set)) {
		log.Warn("internal playout: server.public_url is unset — in-app playback still works, but a media server or Tunarr cannot fetch channel streams; set SERVER_PUBLIC_URL (or server.public_url) to this instance's reachable base URL")
	}

	return playoutBuild{
		observer: playoutObserver, capability: playoutHost.PublishedCapability,
		service:         playoutSvc,
		resolverService: playoutResolverSvc, guide: playoutGuideSvc,
		resolver: playoutRes, host: playoutHost, backendController: backendController,
		setResidentVRAM: func(probe func(context.Context) (float64, string)) { residentVRAM = probe },
		budget:          resourceBudget,
		watched:         watched,
	}, nil
}

// defaultEncodeHostBytes is the floor for one hardware encode's host memory. Real preparation
// children held 0.8–1.4 GiB resident (0.55–1.05 GiB excluding shared driver libraries) in the
// incident that motivated the gate, while the capability probe's synthetic trial peaked at ~0.25 GiB
// on the same host: it encodes testsrc and decodes no real file. The probe can therefore only raise
// the estimate, never lower it below this floor.
const defaultEncodeHostBytes = int64(1) << 30

// encodeMemoryGate bounds hardware encodes by host memory (design §9.1). The reserve and per-encode
// settings are MiB and re-read on every lease; a zero reserve disables the gate. A positive
// per-encode setting is used exactly; otherwise the cost is the larger of the probe's measurement
// and defaultEncodeHostBytes.
func encodeMemoryGate(
	available func() (int64, bool), reserveMiB, perEncodeMiB func() int, measured func() int64,
) admission.MemoryGate {
	return admission.MemoryGate{
		Available: func() (int64, bool) {
			if reserveMiB() <= 0 {
				return 0, false // disabled: report unknown so the gate stays open
			}
			return available()
		},
		Reserve: func() int64 { return int64(reserveMiB()) << 20 },
		PerEncode: func() int64 {
			if v := perEncodeMiB(); v > 0 {
				return int64(v) << 20
			}
			return max(measured(), defaultEncodeHostBytes)
		},
	}
}

// playoutBudgetFacts composes one admission's facts. Once the class probe has measured this host
// (costs), admission is per class and rung, capped by the probed encoder session limit, and the
// operator cap and VRAM shading apply to the measured ceiling. Until then each transcode costs one
// of the measured whole-stream capacity (operator cap and VRAM shading included), and a host that
// measured at most one stream starts sessions on the bottom rung.
func playoutBudgetFacts(
	host admission.HostCPU, hardware bool, measured int, costs *classprobe.MeasuredCosts, effective func(int) int,
	tier playout.Tier, gpuMillicores, appReserveMillicores int,
) admission.BudgetFacts {
	rungs := playout.LadderHeights(tier)
	facts := admission.BudgetFacts{
		Hardware:         hardware,
		CPUAllowance:     admission.PlayoutCPUAllowance(host, hardware, gpuMillicores, appReserveMillicores),
		CPUSource:        host.Source,
		Rungs:            rungs,
		MeasuredCapacity: measured,
	}
	if costs != nil {
		facts.Costs, facts.SessionLimit = costs.Costs, costs.SessionLimit
		if facts.Costs == nil {
			facts.Costs = map[admission.CostKey]admission.ClassCost{} // completed probe, no successful class
		}
		if ceiling := facts.Ceiling(); ceiling > 0 && effective != nil {
			facts.OperatorCap = effective(ceiling)
		}
		return facts
	}
	if measured <= 1 {
		facts.FirstRung = len(rungs) - 1
	}
	return facts
}
