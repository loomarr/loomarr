#!/usr/bin/env bash
# Classify changed repository paths into the smallest trustworthy CI gate set.
#
# Interface: pass paths as arguments, or one path per line on stdin. Pass --all
# when the caller cannot establish a trustworthy diff base. The command prints
# stable key=true|false records suitable for GitHub outputs. An unknown path
# fails closed by selecting every gate.
set -euo pipefail

readonly GATES=(
  contracts go go_full rust postgres web clients apple_mobile apple_tv
  expo_android_mobile expo_android_tv visual e2e tuner image docs agent android policy playout_bench
  diagrams
)

selected=()
strict=false
unknown=false
force_all=false
for ((i = 0; i < ${#GATES[@]}; i++)); do
  selected[i]=false
done

select_gate() {
  local gate="$1" i
  for ((i = 0; i < ${#GATES[@]}; i++)); do
    if [[ "${GATES[$i]}" == "$gate" ]]; then
      selected[i]=true
      return
    fi
  done
  printf 'ci-impact: internal error: unknown gate %q\n' "$gate" >&2
  exit 2
}

select_all() {
  local i
  for ((i = 0; i < ${#GATES[@]}; i++)); do
    selected[i]=true
  done
}

select_all_native_clients() {
  select_gate apple_mobile
  select_gate apple_tv
  select_gate expo_android_mobile
  select_gate expo_android_tv
}

classify() {
  local path="$1"
  local known=false

  # The public repo's real-titles guard (make privacy-verify) needs no routing here: CI's privacy
  # job runs it on every run, whatever changed.

  # knip (run by `make fe` for the web gate and by `make clients` for the clients gate) spans the
  # whole web/ workspace, and web/knip.ts makes every web/scripts/*.{mjs,cjs} a knip entry. Those
  # entries are also named by the Apple and Android script rules below, which select native gates
  # but neither web nor clients, so a change there could alter knip's result unchecked (#1838).
  # This adds the gate without claiming the path, so the path's own classification below still
  # applies.
  case "$path" in
    web/scripts/*.mjs|web/scripts/*.cjs)
      select_gate clients
      ;;
  esac

  # Product Go. Release images compile and embed these source families.
  if [[ "$path" == cmd/releaseverify/*.go || "$path" == internal/tooling/releaseverify/* ]]; then
    known=true
    select_gate policy
    # The repository contracts job runs the root `internal` guard tests, which read these sources
    # too (#4628).
    if [[ "$path" == *.go ]]; then
      select_gate contracts
    fi
  elif [[ "$path" == research/* ]]; then
    # The archived filler research tooling (#1560 D1): its own module, pinned to the core commit
    # it was written against. Nothing ships, links or tests it (`make research-verify` compiles
    # it on demand), so a change there reaches no product gate, like spike/.
    known=true
    select_gate docs
  elif [[ "$path" == *.go || "$path" == go.mod || "$path" == go.sum ]]; then
    known=true
    select_gate contracts
    select_gate go
    # The first Postgres activation is deliberately conservative. The integration
    # target compiles store, backend-transition, and app tests plus their broad Go
    # dependency closure; until a dependency-aware Postgres selector is proven in
    # shadow, every Go source change retains this gate.
    select_gate postgres
    select_gate image
    case "$path" in
      cmd/loomarr/*|internal/app/*|internal/testkit/*|go.mod|go.sum)
        select_gate go_full
        ;;
    esac
  fi


  # The playout bench runs the real pipeline builder, so a change to the builder, the bench itself
  # or its corpus scripts selects it. Independent of the Go gates above: a builder edit still runs
  # those too.
  # The Playout area's other packages sit under internal/playout too; the builder never imports them.
  # internal/playout/hls is selected although cmd/playout-bench does not import it: excluding it
  # would be wrong from the day the bench measures through the packager, and a path list cannot
  # notice that day.
  case "$path" in
    internal/playout/tunarr/*|internal/playout/livetvpublish/*|internal/playout/backendtransition/*|\
    internal/playout/landiscovery/*|internal/playout/watermark/*)
      ;;
    internal/playout/*|cmd/playout-bench/*)
      select_gate playout_bench
      ;;
  esac
  # The watermark goldens are rendered on amd64. The macOS agent job runs them on arm64, which
  # catches any arithmetic that rounds per architecture (#4646). go.mod pins the Go toolchain and
  # go.sum golang.org/x/image: a compiler or x/image bump can change which products fuse. The path
  # is the classifier's grain, so any go.sum change selects the job.
  case "$path" in
    internal/playout/watermark/*|go.mod|go.sum)
      select_gate agent
      ;;
  esac
  # The macOS agent job is the only run under bash 3.2 and BSD tools, so every script and Make
  # module selects it (#4641). This adds the gate without claiming the path.
  case "$path" in
    scripts/*|mk/*)
      select_gate agent
      ;;
  esac
  case "$path" in
    scripts/playout-bench-coverage*)
      # The hardware bench's coverage summary; releaseverify runs its contract test.
      known=true
      select_gate policy
      ;;
    scripts/playout-bench-*|docs/engineering/playout-bench/*)
      known=true
      select_gate playout_bench
      select_gate docs
      ;;
    docs/contributing/playout-bench.md)
      known=true
      select_gate docs
      ;;
    .github/workflows/ci-playout-bench.yml)
      known=true
      select_gate playout_bench
      select_gate policy
      ;;
    .github/workflows/playout-bench.yml)
      # Dispatch- and schedule-only; no pull request executes it, so only policy verifies it.
      known=true
      select_gate policy
      ;;
    Cargo.toml|Cargo.lock|rust-toolchain.toml|deny.toml|rust/*)
      known=true
      select_gate rust
      select_gate image
      ;;
    internal/platform/store/schemadoc/*)
      # The database reference's words: embedded in the binary, rendered by a store test, stored as
      # Postgres comments at boot, and diffed against docs/reference/database.md by db-docs-verify.
      known=true
      select_gate go
      select_gate postgres
      select_gate image
      select_gate policy
      ;;
    internal/platform/store/migrations/*)
      known=true
      select_gate contracts
      select_gate go
      select_gate go_full
      select_gate postgres
      select_gate image
      ;;
    web/apps/mobile/*)
      known=true
      select_gate clients
      select_gate apple_mobile
      select_gate expo_android_mobile
      ;;
    web/apps/tv/*)
      known=true
      select_gate clients
      select_gate apple_tv
      select_gate expo_android_tv
      select_gate android
      ;;
    web/packages/lan-discovery-native/*)
      # Linked by the TV (Android) and both phone apps; the Apple TV build excludes its pod.
      known=true
      select_gate clients
      select_gate apple_mobile
      select_gate apple_tv
      select_gate expo_android_mobile
      select_gate expo_android_tv
      select_gate android
      ;;
    web/packages/crash-reports-native/*)
      # Phone apps only; the pod links into iOS, and the Android phone bundles its JavaScript.
      known=true
      select_gate clients
      select_gate apple_mobile
      select_gate expo_android_mobile
      ;;
    web/packages/native-app/*|web/packages/paired-client/*)
      # The bootstrap and the paired runtime both native apps call: every native client builds them.
      known=true
      select_gate clients
      select_all_native_clients
      select_gate android
      ;;
    web/packages/design-system/*|web/packages/ui/*|web/packages/ui-tv/*)
      known=true
      select_gate clients
      select_all_native_clients
      # Browser Storybook stories render these universal presentation packages
      # directly. Their output is therefore part of the committed visual contract.
      select_gate visual
      select_gate android
      case "$path" in
        web/packages/design-system/src/tokens/*|web/packages/design-system/web-theme.ts|web/packages/design-system/generated/*|web/packages/design-system/scripts/*)
          # The web theme tokens generate the production stylesheet (generated/theme.css) that the web
          # build, its token drift check and the real tuner SPA build consume.
          select_gate web
          select_gate image
          select_gate tuner
          ;;
      esac
      ;;
    web/packages/test-support/*)
      # Test harness only: the browser and shared-client suites import it, and nothing ships it.
      known=true
      select_gate web
      select_gate clients
      ;;
    web/packages/fixtures/src/testcard/*)
      # Test-card filler/guide data is imported only by browser stories and tests. It
      # is not part of either native app graph, so fixture-only UI work must not spend
      # Apple or Android runners.
      known=true
      select_gate web
      select_gate visual
      select_gate image
      ;;
    web/packages/api/*|web/packages/core/*|web/packages/fixtures/*)
      known=true
      select_gate web
      select_gate clients
      select_all_native_clients
      select_gate visual
      select_gate e2e
      select_gate tuner
      select_gate image
      select_gate android
      ;;
    web/packages/player/*)
      known=true
      select_gate web
      select_gate clients
      select_all_native_clients
      # The browser and native adapters share one transport contract. Browser playback
      # reaches the tuner matrix and production image; the native adapters reach every
      # supported client build and Android TV bundle.
      select_gate tuner
      select_gate image
      select_gate android
      ;;
    web/package.json|web/pnpm-lock.yaml|web/pnpm-workspace.yaml|web/.gitignore|web/biome.json|web/tsconfig.base.json)
      known=true
      select_gate web
      select_gate clients
      select_all_native_clients
      select_gate image
      select_gate visual
      select_gate e2e
      select_gate tuner
      select_gate android
      ;;
    web/knip.ts)
      # knip runs inside `make fe` (the web gate) and `make clients` (the clients gate), so every
      # path that selects either one is checked by it. Expo app and native-package diffs select
      # clients only (#1838): keep knip in `make clients` or they merge unchecked.
      known=true
      select_gate web
      ;;
    web/turbo.json)
      # The Frontend job's typecheck and package tests run through Turbo, as the client lanes' do.
      known=true
      select_gate web
      select_gate clients
      ;;
    web/.dependency-cruiser.cjs|web/tsconfig.depcruise.json|web/.rnstorybook/*|web/apps/web/client-platform-proof.html|web/apps/web/src/client-platform-proof/*|web/apps/web/tests/client-platform-proof.*|web/apps/web/vite.client-platform.config.ts)
      known=true
      select_gate clients
      ;;
    web/scripts/test-apple-client.sh|web/scripts/test-apple-client.test.mjs|web/scripts/check-ios-pods-binaries.sh|web/scripts/check-ios-pods-binaries.test.sh|web/scripts/test-apple-client-cache-test.sh|web/scripts/apple-simulator.xcconfig|web/scripts/apple-compilation-cache.xcconfig|web/scripts/validate-apple-compilation-cache.sh|web/scripts/validate-apple-compilation-cache-test.sh|web/scripts/filter-react-native-pods-notice.awk|web/scripts/filter-react-native-pods-notice.test.mjs)
      known=true
      select_gate contracts
      select_gate apple_mobile
      select_gate apple_tv
      ;;
    web/scripts/build-apple-testflight.sh|web/scripts/build-apple-testflight.test.sh)
      # The release script runs only in the main-only apple-testflight workflow, which also reads
      # this classifier's apple_mobile and apple_tv decisions; its test runs in release-verify,
      # which the contracts gate owns.
      known=true
      select_gate contracts
      ;;
    web/scripts/apple-testflight-config.cjs|web/scripts/apple-testflight-config.test.cjs)
      # Both Apple app configs read the release identity from here, so a change uploads both apps.
      # Its test runs in `imports:check`, which the clients gate owns.
      known=true
      select_gate clients
      select_gate apple_mobile
      select_gate apple_tv
      ;;
    web/scripts/build-android-client.sh|web/scripts/with-memory-safe-android-build.cjs|web/scripts/with-memory-safe-android-build.test.cjs)
      known=true
      select_gate contracts
      select_gate expo_android_mobile
      select_gate expo_android_tv
      select_gate android
      ;;
    web/scripts/build-shield-play.sh)
      known=true
      select_gate contracts
      select_gate android
      ;;
    web/scripts/android-ccache-env.sh|web/scripts/build-shield-play.test.sh|web/scripts/install-android-ccache.sh|web/scripts/install-android-ccache.test.sh|web/scripts/verify-android-ccache-evidence.sh)
      # Shared compiler-cache tooling: the TV producer and the CI mobile build both consume it.
      known=true
      select_gate contracts
      select_gate expo_android_mobile
      select_gate android
      ;;
    web/scripts/check-imports.mjs|web/scripts/check-imports.test.mjs)
      known=true
      select_gate clients
      ;;
    web/scripts/*)
      known=true
      select_gate contracts
      select_gate web
      select_gate clients
      select_all_native_clients
      select_gate image
      select_gate visual
      select_gate e2e
      select_gate tuner
      select_gate android
      ;;
    web/*)
      known=true
      select_gate web
      select_gate image
      case "$path" in
        web/apps/web/src/*.test.ts|web/apps/web/src/*.test.tsx|web/apps/web/src/*.spec.ts|web/apps/web/src/*.spec.tsx)
          ;;
        web/apps/web/src/*)
          # Storybook can reach any shipping runtime module through an alias import. Until a
          # committed, generator-verified dependency closure exists, runtime source is the safe
          # visual boundary; unit-test-only modules above are not part of that graph.
          select_gate visual
          ;;
      esac
      case "$path" in
        web/apps/web/src/*.test.ts|web/apps/web/src/*.test.tsx|web/apps/web/src/*.spec.ts|web/apps/web/src/*.spec.tsx|web/apps/web/src/*.stories.ts|web/apps/web/src/*.stories.tsx)
          ;;
        web/apps/web/src/*)
          # The tuner matrix imports the shipping SPA and exercises its real HLS controller.
          # Until a committed dependency closure proves a narrower boundary, every runtime
          # source can change that path; unit/spec/story-only modules are not shipped.
          select_gate tuner
          ;;
      esac
      case "$path" in
        web/apps/web/public/*|web/apps/web/tests/visual/*|*.stories.ts|*.stories.tsx|*.snap|*.css)
          select_gate visual
          ;;
      esac
      case "$path" in
        web/apps/web/tests/e2e/*|web/apps/web/tests/smoke/*|web/apps/web/src/auth/*|web/apps/web/src/routes/*|web/apps/web/src/wizard/*)
          select_gate e2e
          ;;
      esac
      case "$path" in
        web/apps/web/tests/e2e/tuner-*|web/apps/web/tests/e2e/route-timing*|web/apps/web/src/channels/channel-watch/*|web/apps/web/src/channels/guide-*|web/apps/web/src/channels/tuner-*|web/apps/web/src/channels/use-watch-player/*)
          select_gate tuner
          ;;
      esac
      case "$path" in
        web/package.json|web/pnpm-lock.yaml|web/apps/web/package.json|web/apps/web/playwright*|web/apps/web/.storybook/*)
          select_gate visual
          select_gate e2e
          select_gate tuner
          ;;
        web/apps/web/index.html|web/apps/web/tsconfig.json|web/apps/web/tsr.config.json|web/apps/web/vite.config.ts)
          select_gate visual
          select_gate e2e
          select_gate tuner
          ;;
      esac
      ;;
    api/openapi.yaml)
      known=true
      select_gate contracts
      select_gate go
      select_gate go_full
      select_gate web
      select_gate clients
      select_gate visual
      select_gate e2e
      select_gate tuner
      select_gate image
      ;;
    api/vendor/*)
      known=true
      select_gate contracts
      select_gate go
      ;;
    android/*)
      known=true
      select_gate android
      ;;
    store-listing/android-tv/*)
      known=true
      select_gate android
      ;;
    Dockerfile)
      known=true
      select_gate contracts
      select_gate go
      select_gate go_full
      select_gate image
      select_gate policy
      ;;
    LICENSE|THIRD_PARTY_NOTICES.md)
      known=true
      select_gate contracts
      select_gate image
      ;;
    observability/*)
      known=true
      select_gate contracts
      ;;
    .dockerignore)
      known=true
      select_gate image
      ;;
    docs/get-started.md|docs/guides/*|docs/explanation/*)
      known=true
      select_gate contracts
      select_gate go
      select_gate go_full
      select_gate image
      select_gate docs
      ;;
    docs/design.md|docs/reference/*|docs/contributing/ci.md|README.md)
      known=true
      select_gate docs
      select_gate policy
      ;;
    # D2 sources, their generated SVGs and the render helpers: the docs job re-renders them and
    # fails on drift (`make diagrams-verify`, #1622), a Docker step other docs changes skip.
    docs/diagrams/*)
      known=true
      select_gate docs
      select_gate diagrams
      ;;
    # The shared Claude settings run a session-start hook; agent-assets-verify guards what they hold.
    .claude/settings.json)
      known=true
      select_gate docs
      select_gate agent
      ;;
    docs/*|project/*|CHANGELOG.md|CODE_OF_CONDUCT.md|CONTRIBUTING.md|SECURITY.md|CLAUDE.md|AGENTS.md|CONTEXT.md|PRODUCT.md|PROGRESS.md|docs-site/*|.agents/*|.claude/*|.vale|.vale/*|.vale.ini|lychee.toml|.markdownlint*|.github/CODEOWNERS|.github/ISSUE_TEMPLATE/*|.github/PULL_REQUEST_TEMPLATE.md)
      known=true
      select_gate docs
      ;;
    .graphifyignore)
      # Graphify's scan scope. The graph itself is generated on demand and never
      # committed (#1565), so this file cannot affect a binary, client or contract.
      known=true
      select_gate docs
      ;;
    design/*)
      known=true
      select_gate docs
      ;;
    spike/*)
      # Throwaway measurement scripts and results behind project/SPIKE-*.md. Nothing builds,
      # ships or imports them (a spike's Go code is its own module, outside ./...).
      known=true
      select_gate docs
      ;;
	internal/testkit/postgresimage/image.go|internal/testkit/postgresimage/image.txt)
		known=true
		select_gate contracts
		select_gate go
		select_gate go_full
		select_gate postgres
		select_gate image
		select_gate policy
		;;
	internal/testkit/ryukimage/image.txt)
		known=true
		select_gate postgres
      select_gate policy
      ;;
    internal/testkit/fixtures/*)
      known=true
      select_gate go
      select_gate go_full
      ;;
    internal/eval/testdata/*)
      known=true
      select_gate contracts
      select_gate go
      ;;
    internal/channels/recommend/testdata/*)
      known=true
      select_gate contracts
      select_gate go
      ;;
    cmd/eval/internal/plannerreference/testdata/*)
      known=true
      select_gate contracts
      select_gate go
      ;;
    internal/media/defects/corpus/*)
      # The defect floor's labelled synthetic corpus (#2034), embedded by corpus.go. The image
      # gate runs `make test-ffmpeg`, the only job that renders and scores it.
      known=true
      select_gate contracts
      select_gate go
      select_gate image
      ;;
    internal/filler/location/*.gz|internal/filler/location/*.json)
      # Generated runtime indexes are embedded by data.go. They can change location
      # behavior and the production image, but they are not inputs to any native client.
      known=true
      select_gate contracts
      select_gate go
      select_gate image
      ;;
    internal/filler/station/*.gz|internal/filler/station/*.json)
      # The generated station seed is embedded by seed.go and applied by every store open,
      # so it reaches the Postgres store suite as well as the image.
      known=true
      select_gate contracts
      select_gate go
      select_gate postgres
      select_gate image
      ;;
    internal/demolibrary/*.json)
      # The open content pack manifest (#2268), embedded by pack.go. Only the demo tool and the
      # package's own tests read it; the release image never carries it.
      known=true
      select_gate contracts
      select_gate go
      ;;
    cmd/station-data/*.rq|cmd/station-data/*.tsv)
      # Generator inputs only: a change matters once `go generate` rewrites the seed above.
      known=true
      select_gate contracts
      select_gate go
      ;;
    internal/playout/watermark/raster/LICENSE)
      # The BSD licence of the forked golang.org/x/image/vector rasterizer. No code reads it;
      # THIRD_PARTY_NOTICES.md cites it.
      known=true
      select_gate contracts
      ;;
    internal/playout/watermark/fonts/*)
      # The Plate bug's typeface and its licence, embedded by render.go. They change the rendered
      # watermark and the production image, but no native client reads them.
      known=true
      select_gate contracts
      select_gate go
      select_gate image
      ;;
    internal/playout/*.cl)
      # OpenCL kernels embedded by the pipeline builder (watermark.go) and run by ffmpeg's
      # program_opencl in the playout graph. The playout bench is selected above.
      known=true
      select_gate contracts
      select_gate go
      select_gate image
      ;;
    internal/tooling/releaseverify/testdata/*)
      # Release verification is policy-only above; its golden inputs must retain that boundary
      # instead of falling through to the generic Go-package fixture rule.
      known=true
      select_gate policy
      ;;
    internal/filler/curated/*)
      # The curated sources list (#2035) is embedded in the filler package and read at boot; the
      # scheduled curated-sources workflow checks it against the live providers.
      known=true
      select_gate contracts
      select_gate go
      ;;
    internal/testdata/*|internal/*/testdata/*)
      # The first form is the root package's ledgers (history-comments.txt), read by the
      # architecture tests in package internal. Go package fixtures belong to their owning package's tests. Treating a new fixture
      # directory as unknown used to fan ordinary backend work out to every Apple/Android and
      # browser gate even though no native client consumes the file.
      known=true
      select_gate contracts
      select_gate go
      ;;
    internal/platform/web/dist/*)
      known=true
      select_gate contracts
      select_gate go
      select_gate go_full
      select_gate image
      select_gate web
      ;;
    brand-assets.lock.json)
      known=true
      select_gate clients
      select_gate android
      ;;
    scripts/*)
      known=true
      case "$path" in
        scripts/agent*|scripts/changed-paths*|scripts/go-direct-impact*|scripts/test-affected*) select_gate agent; select_gate policy ;;
        # `make bootstrap`/`doctor` and the macOS playout bench share this install.
        scripts/macos-ffmpeg.sh|scripts/macos-ffmpeg.pins) select_gate agent; select_gate policy; select_gate playout_bench ;;
        scripts/apple-compilation-cache*) select_gate contracts; select_gate apple_mobile; select_gate apple_tv; select_gate policy ;;
        scripts/ci-ffmpeg.sh|scripts/go-mod-download.sh) select_gate contracts; select_gate go; select_gate go_full; select_gate policy ;;
        # Rewrites the FFmpeg pin evidence that internal/tooling/releaseverify (contracts) verifies.
        scripts/ffmpeg-pin-refresh.sh) select_gate contracts; select_gate policy ;;
        # A weekly report script: no product gate consumes it.
        scripts/expo-patch-check.sh) select_gate policy ;;
        scripts/go-certification-lanes.tsv|scripts/go-race-policy.sh|scripts/go-race-weights.tsv|scripts/go-shard.sh|scripts/go-split-lanes.tsv|scripts/go-test-lane.sh|scripts/go-test-packages.sh) select_gate contracts; select_gate go; select_gate go_full; select_gate policy ;;
        scripts/ensure-container-image.sh) select_gate contracts; select_gate postgres; select_gate visual; select_gate e2e; select_gate tuner; select_gate policy ;;
        scripts/tuner-args*|scripts/flake-quarantine*) select_gate tuner; select_gate policy ;;
        scripts/run-playwright-container.sh) select_gate contracts; select_gate visual; select_gate e2e; select_gate tuner; select_gate policy ;;
        # Selection policy is control-plane code. Product gates validate files they consume;
        # the always-on policy job independently validates this classifier and its fixtures.
        scripts/ci-impact.sh) select_gate policy ;;
        scripts/ci-impact*|scripts/ci-diff-base*|scripts/ci-dispatch-scope*|scripts/ci-run-metrics*|scripts/ci-merge-queue-policy*|scripts/ci-merge-gate*|scripts/ci-cache-retention*|scripts/ci-assurance-alert*|scripts/testdata/ci-*) select_gate policy ;;
        # The merge gate and the policy job run the migration order check and its self-test.
        scripts/check-migration-order*) select_gate policy ;;
        scripts/dev-*) select_gate contracts; select_gate agent ;;
        # Local-only dev watchers; the agent gate runs their tests and shellcheck.
        scripts/dev/*) select_gate agent ;;
        # Release admission and artifact download inspect existing evidence; changing them does
        # not change the bundle. The signer is exercised by the Android build and remains an input.
        scripts/validate-android-release-source*|scripts/download-android-ci-artifact.sh) select_gate policy ;;
		scripts/android-ccache-promotion*) select_gate android; select_gate policy ;;
        scripts/sign-android-ci-artifact.sh) select_gate android; select_gate policy ;;
        scripts/android-*.sh|scripts/build-android-beta.sh|scripts/check-android-release-env.sh|scripts/generate-android-tv-brand.sh|scripts/publish-android-beta.sh|scripts/test-android-release.sh|scripts/test-android-release-emulator.sh) select_gate android ;;
        scripts/generate-brand-assets.mjs|scripts/check-brand-assets.mjs) select_gate clients; select_gate android ;;
        scripts/check-fe-bundle.mjs) select_gate web; select_gate image ;;
        # Repository contracts, release tooling, and operator helpers the contracts job lints or
        # invokes. Each is named: a new script is not contracts-only until someone says so.
        scripts/center-android-tv-emulator.js|scripts/check-agent-assets.sh|scripts/check-private-fixtures.sh|scripts/check-release-docs-gate.sh|scripts/check-release-tag.sh|scripts/check-tags.sh) select_gate contracts ;;
        scripts/ci-lane-test.sh|scripts/ci-lane.sh|scripts/codeql-impact-test.sh|scripts/codeql-impact.sh|scripts/deadcode.sh|scripts/generate-release-notes.sh|scripts/go-impact-test.sh|scripts/research-run.sh) select_gate contracts ;;
        scripts/image-parallelism-bench.sh|scripts/latency-sweep.sh|scripts/playout-diag.sh|scripts/run-android-tv-emulator.sh|scripts/test-android-release-emulator-contract-test.sh) select_gate contracts ;;
        scripts/validate-release-source-test.sh|scripts/validate-release-source.sh) select_gate contracts ;;
        # ⚠ One pattern per line below, never before a `|`. release-verify's container audit reads
        # this file as shell, so a script name followed by `|` looks like a pipeline command. If the
        # audit counts that script as acquiring containers (an engine call, or a variable
        # executable such as "$gh_bin"), this classifier, run by the agent harness, would count too.
        # Scripts with container tooling are listed here conservatively.
        scripts/go-impact.sh) select_gate contracts ;;
        scripts/go-race-weights-refresh.sh) select_gate contracts ;;
        scripts/check-compose.sh) select_gate contracts ;;
        scripts/check-release-image-absence.sh) select_gate contracts ;;
        # The CI policy job runs and shellchecks it on every run.
        scripts/check-retired.sh) select_gate policy ;;
        scripts/shellcheck.sh) select_gate policy ;;
        # Run by the curated-sources workflow against live providers; contracts shellchecks it.
        scripts/check-curated-sources.sh) select_gate contracts ;;
        # The docs gate's inline-path check (ci-docs.yml, `make docs-lint-paths`) and its allowlist.
        scripts/check-doc-paths*) select_gate docs ;;
        # The docs screenshot capture (`make docs-capture`) is a manual operator helper; no gate
        # runs it, and its output is committed images the docs gates already check.
        scripts/docs-capture/*) select_gate contracts ;;
        # The Shield certification runners (#1037) drive a device by hand; the contracts job
        # lints them and runs their analyser test (release-verify).
        scripts/shield-cert/*) select_gate contracts ;;
        # The resource-pass tools (#1794) run by hand against a live backend, like latency-sweep;
        # no gate runs them, and the contracts job lints them.
        scripts/perf/*) select_gate contracts ;;
        scripts/generate-diagrams.sh)
          select_gate contracts
          select_gate docs
          select_gate diagrams
          ;;
        scripts/merge-release-digests.sh) select_gate contracts ;;
        scripts/observability-dev-runtime-test.sh) select_gate contracts ;;
        scripts/observability-dev-test.sh) select_gate contracts ;;
        scripts/demo-site.sh|scripts/staging.sh|scripts/staging-test.sh|scripts/check-hardware-gate.sh|scripts/check-hardware-gate-test.sh) select_gate contracts ;;
        # A glob, because release verification reads a literal path here as a command CI may run,
        # and this one runs a container on a household backup. Only a maintainer runs it.
        scripts/migration-rehearsal.*) select_gate contracts ;;
        # A glob for the same reason: it publishes release assets, and only a maintainer runs it.
        scripts/mirror-demo-pack.*) select_gate contracts ;;
        scripts/observability-dev.sh) select_gate contracts ;;
        # make db-view, run by hand; compose-verify renders its Compose file.
        scripts/db-view.sh) select_gate contracts ;;
        scripts/publish-release-image.sh) select_gate contracts ;;
        scripts/smoke.sh) select_gate contracts ;;
        scripts/verify-observability.sh) select_gate contracts ;;
        scripts/watermark-overlay-matrix.sh) select_gate contracts ;;
        # Fail closed: a script no rule names may be invoked by any gate, so it selects every
        # gate until it is classified here (#1570).
        *) known=false ;;
      esac
      ;;
    # orca.yaml is Orca's adapter over scripts/agent.sh, like the Make module that wraps it.
    mk/agent.mk|orca.yaml)
      known=true
      select_gate agent
      select_gate policy
      ;;
    mk/check.mk)
      known=true
      select_gate contracts
      select_gate go
      select_gate go_full
      select_gate rust
      select_gate postgres
      select_gate policy
      ;;
    mk/eval.mk)
      known=true
      select_gate contracts
      select_gate go
      select_gate policy
      ;;
    mk/build.mk)
      known=true
      select_gate contracts
      select_gate go
      select_gate rust
      select_gate image
      select_gate agent
      select_gate policy
      ;;
    mk/store.mk)
      known=true
      select_gate contracts
      select_gate go
      select_gate postgres
      select_gate policy
      ;;
    # Cache warming is not a gate: it compiles test binaries on main pushes and runs none. The
    # policy job verifies its workflow registration and that no gate can reach compile-only mode.
    mk/cache-warm.mk)
      known=true
      select_gate policy
      ;;
    mk/contracts.mk)
      known=true
      select_gate contracts
      select_gate go
      select_gate docs
      select_gate policy
      ;;
    # mk/docs.mk pins the D2 image the diagram step renders with.
    mk/docs.mk)
      known=true
      select_gate docs
      select_gate policy
      select_gate diagrams
      ;;
    mk/frontend.mk)
      known=true
      select_gate web
      select_gate clients
      select_all_native_clients
      select_gate visual
      select_gate e2e
      select_gate tuner
      select_gate image
      select_gate android
      select_gate policy
      ;;
    mk/smoke.mk)
      known=true
      select_gate contracts
      select_gate policy
      ;;
    mk/android.mk)
      known=true
      select_gate android
      select_gate policy
      ;;
    Makefile)
      known=true
      select_all
      ;;
    .github/workflows/ci.yml|.github/workflows/merge-gate.yml)
      known=true
      select_gate policy
      ;;
    .github/workflows/ci-agent.yml)
      known=true
      select_gate agent
      select_gate policy
      ;;
    .github/workflows/ci-rust-contracts.yml|.github/workflows/ci-image-certification.yml)
      known=true
      select_gate rust
      select_gate policy
      ;;
    .github/workflows/ci-go-contracts.yml)
      known=true
      select_gate contracts
      select_gate policy
      ;;
    .github/workflows/ci-go.yml)
      known=true
      select_gate go
      select_gate go_full
      select_gate policy
      ;;
    .github/workflows/ci-postgres.yml)
      known=true
      select_gate postgres
      select_gate policy
      ;;
    .github/workflows/ci-frontend.yml)
      known=true
      select_gate web
      select_gate policy
      ;;
    .github/workflows/ci-clients.yml)
      known=true
      select_gate clients
      select_gate policy
      ;;
    .github/workflows/ci-apple-mobile.yml)
      known=true
      select_gate apple_mobile
      select_gate policy
      ;;
    .github/workflows/ci-expo-android-mobile.yml)
      known=true
      select_gate expo_android_mobile
      select_gate policy
      ;;
    .github/workflows/ci-apple-tv.yml)
      known=true
      select_gate apple_tv
      select_gate policy
      ;;
    .github/workflows/ci-apple-cache-validation.yml)
      known=true
      select_gate apple_mobile
      select_gate apple_tv
      select_gate policy
      ;;
    .github/workflows/apple-compilation-cache.yml)
      known=true
      select_gate apple_mobile
      select_gate apple_tv
      select_gate policy
      ;;
    .github/workflows/ci-playwright.yml)
      known=true
      select_gate visual
      select_gate e2e
      select_gate policy
      ;;
    .github/workflows/ci-tuner.yml)
      known=true
      select_gate tuner
      select_gate policy
      ;;
    .github/workflows/ci-image.yml)
      known=true
      select_gate image
      select_gate policy
      ;;
    .github/workflows/ci-docs.yml)
      known=true
      select_gate docs
      select_gate policy
      select_gate diagrams
      ;;
    .github/workflows/ci-android.yml)
      known=true
      select_gate android
      select_gate policy
      ;;
    # Workflows whose product checks run elsewhere (release, maintenance, reporting, cache
    # housekeeping). There is no .github/workflows/* catch-all: a workflow no rule names is
    # unknown and selects every gate until it is classified (#1570).
    .github/workflows/android-beta.yml|.github/workflows/android-ccache-promotion.yml|.github/workflows/cache-cleanup.yml|.github/workflows/ci-go-cache-warm.yml|.github/workflows/codeql.yml|.github/workflows/curated-sources.yml|.github/workflows/staging.yml|.github/workflows/deadcode.yml|.github/workflows/ffmpeg-pin-refresh.yml|.github/workflows/go-maintenance.yml|.github/workflows/image-benchmark.yml|.github/workflows/merge-gate-cache.yml|.github/workflows/apple-testflight.yml|.github/workflows/pages.yml|.github/workflows/release-notes.yml|.github/workflows/release.yml|.github/workflows/rust-maintenance.yml|.github/workflows/visual-baselines.yml|.github/workflows/visual-baselines-render.yml|.github/workflows/expo-patches.yml)
      known=true
      select_gate policy
      ;;
    renovate.json|.github/dependabot.yml) # retired-ok: deleting the legacy config must still select policy gates
	  known=true
	  select_gate contracts
	  select_gate policy
	  ;;
    .node-version)
      # Every setup-node step reads this pin (`node-version-file`), so it is a build input of each
      # gate that installs Node. The agent harness reads it too (`make doctor`), and the contracts
      # gate ties the Dockerfile's node image tag to it (releaseverify).
      known=true
      select_gate contracts
      select_gate agent
      select_gate web
      select_gate clients
      select_all_native_clients
      select_gate visual
      select_gate e2e
      select_gate tuner
      select_gate docs
      select_gate android
      ;;
    docker/*|.air.toml|.env.example|.golangci.yml|.editorconfig|.gitignore|.vscode/*|.github/actionlint.yaml|.github/actionlint.yml|skills-lock.json)
      known=true
      select_gate contracts
      case "$path" in
        docker/compose.dev*) select_gate agent ;;
        docker/compose.yaml|docker/compose.demo.yaml) select_gate go; select_gate go_full ;;
      esac
      ;;
  esac

  if [[ "$known" == false ]]; then
    printf 'ci-impact: unknown path %q; selecting every gate\n' "$path" >&2
    unknown=true
    select_all
  fi
}

while (($#)); do
  case "$1" in
    --check-known)
      strict=true
      shift
      ;;
    --all)
      force_all=true
      shift
      ;;
    --)
      shift
      break
      ;;
    *) break ;;
  esac
done

if [[ "$force_all" == true ]]; then
  if (($#)); then
    printf 'ci-impact: --all does not accept paths\n' >&2
    exit 2
  fi
  select_all
elif (($#)); then
  for path in "$@"; do
    [[ -n "$path" ]] && classify "$path"
  done
else
  while IFS= read -r path; do
    [[ -n "$path" ]] && classify "$path"
  done
fi

if [[ "$strict" == true && "$unknown" == true ]]; then
  exit 1
fi

for ((i = 0; i < ${#GATES[@]}; i++)); do
  printf '%s=%s\n' "${GATES[$i]}" "${selected[$i]}"
done
