package releaseverify

import (
	"fmt"
	"slices"
	"strconv"

	"gopkg.in/yaml.v3"
)

type workflowJobContextKey struct {
	workflow string
	job      string
}

type workflowJobContextAuthority struct {
	name            string
	runsOn          string
	needs           string
	needsList       []string
	timeoutMinutes  int
	environmentName string
	environmentURL  string
	// cacheMode is the job's declared Actions cache access, which verifyWorkflowTopology checks.
	// Empty means the job declares none and takes GitHub's default for its trigger.
	cacheMode string
	strategy  *workflowStrategyAuthority
}

type workflowStrategyAuthority struct {
	shards  []int
	lanes   []string
	include []workflowMatrixEntryAuthority
	// appsFrom is the exact expression a matrix computed by an earlier job reads its `app`
	// values from.
	appsFrom string
}

type workflowMatrixEntryAuthority struct {
	platform string
	runner   string
	arch     string
}

func workflowJobContextAuthorityEntries() map[workflowJobContextKey]workflowJobContextAuthority {
	return map[workflowJobContextKey]workflowJobContextAuthority{
		{workflow: "android-ccache-promotion.yml", job: "promote"}: {name: "Promote verified Android compiler cache", runsOn: "ubuntu-latest", timeoutMinutes: 15, cacheMode: "write"},
		{workflow: "android-beta.yml", job: "release"}:             {name: "Verify, sign, and optionally publish Android TV beta", runsOn: "ubuntu-latest", environmentName: "android-beta"},
		{workflow: "apple-testflight.yml", job: "plan"}:            {name: "Decide which Apple apps this run releases", runsOn: "ubuntu-latest"},
		{workflow: "apple-testflight.yml", job: "release"}: {
			name: "Archive, verify, and optionally upload the ${{ matrix.app }} beta", runsOn: "xcode-27", needs: "plan", timeoutMinutes: 90, environmentName: "ios-testflight",
			strategy: &workflowStrategyAuthority{appsFrom: appleTestFlightAppsMatrix},
		},
		{workflow: "apple-compilation-cache.yml", job: "plan"}:    {name: "Find the current fingerprint's generation", runsOn: "xcode-27", timeoutMinutes: 10},
		{workflow: "apple-compilation-cache.yml", job: "publish"}: {name: "Publish validated Apple compilation cache", runsOn: "xcode-27", needs: "plan", timeoutMinutes: 75},
		{workflow: "cache-cleanup.yml", job: "cleanup"}:           {name: "Drop the closed PR's caches", runsOn: "ubuntu-latest"},
		{workflow: "ci-agent.yml", job: "run"}:                    {name: "Agent harness (macOS)", runsOn: "macos-latest"},
		{workflow: "ci-android.yml", job: "run"}:                  {name: "Android TV — React Native Play bundle", runsOn: "ubuntu-latest"},
		{workflow: "ci-apple-mobile.yml", job: "run"}:             {name: "Apple mobile — native build + launch", runsOn: "xcode-27", timeoutMinutes: 75},
		{workflow: "ci-apple-tv.yml", job: "run"}:                 {name: "Apple TV — native build + launch", runsOn: "xcode-27", timeoutMinutes: 60},

		{workflow: "ci-expo-android-mobile.yml", job: "run"}: {name: "Expo Android mobile — native build", runsOn: "ubuntu-latest"},

		{workflow: "ci-apple-cache-validation.yml", job: "producer"}: {name: "Apple compilation cache — produce on Xcode 27", runsOn: "xcode-27", timeoutMinutes: 75},
		{workflow: "ci-apple-cache-validation.yml", job: "consumer"}: {name: "Apple compilation cache — consume on distinct Xcode 27 runner", runsOn: "xcode-27", needsList: []string{"producer"}, timeoutMinutes: 75},

		{workflow: "ci-clients.yml", job: "run"}:             {name: "Shared clients — ${{ matrix.lane }}", runsOn: "ubuntu-latest", strategy: &workflowStrategyAuthority{lanes: []string{"checks", "mobile-tests", "tv-tests", "mobile", "tv"}}},
		{workflow: "ci-docs.yml", job: "run"}:                {name: "Docs — links + structure + prose", runsOn: "ubuntu-latest"},
		{workflow: "ci-frontend.yml", job: "run"}:            {name: "Frontend — ${{ matrix.shard == 7 && 'biome + build' || matrix.shard == 8 && 'typecheck + package tests' || format('web unit ({0}/6)', matrix.shard) }}", runsOn: "ubuntu-latest", strategy: &workflowStrategyAuthority{shards: []int{1, 2, 3, 4, 5, 6, 7, 8}}},
		{workflow: "ci-go-contracts.yml", job: "run"}:        {name: "Go — repository contracts (${{ matrix.shard }}/${{ strategy.job-total }})", runsOn: "ubuntu-latest", strategy: &workflowStrategyAuthority{shards: []int{1, 2}}},
		{workflow: "ci-go-cache-warm.yml", job: "run"}:       {name: "Warm Go build cache (${{ matrix.lane }})", runsOn: "ubuntu-latest", timeoutMinutes: 30, strategy: &workflowStrategyAuthority{lanes: []string{"1/2", "2/2", "certification-1/4", "certification-2/4", "certification-3/4", "certification-4/4", "scan-race-1/2", "scan-race-2/2", "scan-plain", "store-race-1/3", "store-race-2/3", "store-race-3/3", "postgres"}}},
		{workflow: "ci-go-cache-warm.yml", job: "contracts"}: {name: "Warm Go contracts cache", runsOn: "ubuntu-latest", timeoutMinutes: 30},
		{workflow: "ci-go-cache-warm.yml", job: "pnpm"}:      {name: "Warm pnpm store", runsOn: "ubuntu-latest", timeoutMinutes: 30},
		{workflow: "ci-go-cache-warm.yml", job: "ffmpeg"}:    {name: "Warm production FFmpeg archive", runsOn: "ubuntu-latest", timeoutMinutes: 30},
		{workflow: "ci-go.yml", job: "run"}:                  {name: "Go — race-policy tests (${{ matrix.lane }})", runsOn: "ubuntu-latest", timeoutMinutes: 15, strategy: &workflowStrategyAuthority{lanes: []string{"1/2", "2/2", "certification-1/4", "certification-2/4", "certification-3/4", "certification-4/4", "scan-race-1/2", "scan-race-2/2", "scan-plain", "store-race-1/3", "store-race-2/3", "store-race-3/3"}}},
		{workflow: "ci-image-certification.yml", job: "run"}: {name: "Rust image — runtime certification", runsOn: "ubuntu-latest"},
		{workflow: "ci-image.yml", job: "run"}: {
			name: "Image — release build (${{ matrix.platform }})", runsOn: "${{ matrix.runner }}", timeoutMinutes: 45,
			strategy: &workflowStrategyAuthority{include: []workflowMatrixEntryAuthority{{platform: "linux/amd64", runner: "ubuntu-24.04"}, {platform: "linux/arm64", runner: "ubuntu-24.04-arm"}}},
		},
		{workflow: "ci-playwright.yml", job: "run"}:                    {name: "Playwright — visual + a11y + e2e (${{ matrix.shard }}/${{ strategy.job-total }})", runsOn: "ubuntu-latest", strategy: &workflowStrategyAuthority{shards: []int{1, 2, 3, 4}}},
		{workflow: "ci-postgres.yml", job: "run"}:                      {name: "Store conformance (Postgres, ${{ matrix.lane }})", runsOn: "ubuntu-latest", strategy: &workflowStrategyAuthority{lanes: postgresSuites()}},
		{workflow: "ci-rust-contracts.yml", job: "run"}:                {name: "Rust — repository contracts", runsOn: "ubuntu-latest"},
		{workflow: "ci-tuner.yml", job: "run"}:                         {name: "Tuner — Chromium + Firefox + WebKit", runsOn: "macos-latest"},
		{workflow: "codeql.yml", job: "changes"}:                       {name: "CodeQL — select languages", runsOn: "ubuntu-latest"},
		{workflow: "codeql.yml", job: "analyze-actions"}:               {name: "CodeQL — Actions", runsOn: "ubuntu-latest", needs: "changes"},
		{workflow: "codeql.yml", job: "analyze-go"}:                    {name: "CodeQL — Go", runsOn: "ubuntu-latest", needs: "changes"},
		{workflow: "codeql.yml", job: "analyze-javascript-typescript"}: {name: "CodeQL — JavaScript/TypeScript", runsOn: "ubuntu-latest", needs: "changes"},
		{workflow: "codeql.yml", job: "analyze-python"}:                {name: "CodeQL — Python", runsOn: "ubuntu-latest", needs: "changes"},
		{workflow: "codeql.yml", job: "analyze-ruby"}:                  {name: "CodeQL — Ruby", runsOn: "ubuntu-latest", needs: "changes"},
		{workflow: "codeql.yml", job: "analyze-rust"}:                  {name: "CodeQL — Rust", runsOn: "ubuntu-latest", needs: "changes"},
		{workflow: "ci.yml", job: "ci-policy"}:                         {name: "CI policy — workflow, harness, and docs contracts", runsOn: "ubuntu-latest", needs: "changes"},
		{workflow: "ci.yml", job: "changes"}:                           {name: "What changed", runsOn: "ubuntu-latest"},
		{workflow: "ci.yml", job: "privacy"}:                           {name: "Privacy — real titles and private fixtures", runsOn: "ubuntu-latest"},
		{workflow: "ci.yml", job: "ci-ok"}: {
			name: "${{ github.event_name == 'merge_group' && 'CI assurance' || 'CI' }}", runsOn: "ubuntu-latest",
			needsList: []string{"changes", "release-candidate-scope", "full-manual-scope", "ci-policy", "privacy", "agent-harness-macos", "rust-contracts", "go-contracts", "image-certification", "go", "store-postgres", "frontend", "clients", "apple-mobile", "apple-tv", "apple-cache-validation", "expo-android-mobile", "playwright", "tuner", "image", "docs", "android", "playout-bench"},
		},
		{workflow: "image-benchmark.yml", job: "benchmark"}: {
			name: "AVIF ladders (${{ matrix.platform }})", runsOn: "${{ matrix.runner }}", timeoutMinutes: 30,
			strategy: &workflowStrategyAuthority{include: []workflowMatrixEntryAuthority{{platform: "linux-amd64", runner: "ubuntu-24.04"}, {platform: "linux-arm64", runner: "ubuntu-24.04-arm"}}},
		},
		{workflow: "ci-playout-bench.yml", job: "run"}:        {name: "Playout bench — software-only pipeline", runsOn: "ubuntu-latest", timeoutMinutes: 25},
		{workflow: "playout-bench.yml", job: "macos"}:         {name: "macos-15 — VideoToolbox", runsOn: "macos-15", timeoutMinutes: 40},
		{workflow: "playout-bench.yml", job: "gpu-t4"}:        {name: "GitHub T4 GPU — NVENC", runsOn: "${{ vars.PLAYOUT_BENCH_T4_RUNNER }}", timeoutMinutes: 40},
		{workflow: "playout-bench.yml", job: "arc"}:           {name: "Self-hosted — Intel Arc (VAAPI)", runsOn: "loomarr-playout-arc", timeoutMinutes: 60},
		{workflow: "playout-bench.yml", job: "geforce"}:       {name: "Self-hosted — NVIDIA GeForce (NVENC)", runsOn: "loomarr-playout-geforce", timeoutMinutes: 60},
		{workflow: "playout-bench.yml", job: "coverage"}:      {name: "Hardware coverage", runsOn: "ubuntu-latest", needsList: playoutBenchHardwareLegs(), timeoutMinutes: 5},
		{workflow: "pages.yml", job: "build"}:                 {name: "Build", runsOn: "ubuntu-latest"},
		{workflow: "pages.yml", job: "deploy"}:                {name: "Deploy", runsOn: "ubuntu-latest", needs: "build", environmentName: "github-pages", environmentURL: "${{ steps.deployment.outputs.page_url }}"},
		{workflow: "release-notes.yml", job: "publish-notes"}: {name: "Publish GitHub Release notes", runsOn: "ubuntu-latest"},
		{workflow: "release.yml", job: "build"}: {
			name: "Build image (${{ matrix.platform }})", runsOn: "${{ matrix.runner }}",
			strategy: &workflowStrategyAuthority{include: []workflowMatrixEntryAuthority{{platform: "linux/amd64", runner: "ubuntu-24.04", arch: "amd64"}, {platform: "linux/arm64", runner: "ubuntu-24.04-arm", arch: "arm64"}}},
		},
		{workflow: "release.yml", job: "publish"}:                {name: "Sign and publish image", runsOn: "ubuntu-latest", needs: "build"},
		{workflow: "curated-sources.yml", job: "check"}:          {name: "Check the curated sources", runsOn: "ubuntu-24.04", timeoutMinutes: 15},
		{workflow: "staging.yml", job: "build-image"}:            {name: "Build the commit's image", runsOn: "ubuntu-24.04", timeoutMinutes: 45},
		{workflow: "staging.yml", job: "control"}:                {name: "Run the staging action", runsOn: "ubuntu-24.04", needs: "build-image", timeoutMinutes: 100},
		{workflow: "deadcode.yml", job: "report"}:                {name: "Unreachable functions against the baseline", runsOn: "ubuntu-24.04", timeoutMinutes: 30},
		{workflow: "merge-gate.yml", job: "run"}:                 {name: "CI", runsOn: "ubuntu-latest", timeoutMinutes: 10},
		{workflow: "merge-gate-cache.yml", job: "run"}:           {name: "Warm merge gate cache", runsOn: "ubuntu-latest", timeoutMinutes: 15},
		{workflow: "go-maintenance.yml", job: "vulnerabilities"}: {name: "Reachable known vulnerabilities", runsOn: "ubuntu-24.04", timeoutMinutes: 20},
		{workflow: "go-maintenance.yml", job: "library-scale"}:   {name: "Library scan at household size", runsOn: "ubuntu-24.04", timeoutMinutes: 20},
		{workflow: "expo-patches.yml", job: "report"}:            {name: "Report newer Expo patches", runsOn: "ubuntu-24.04", timeoutMinutes: 20},
		{workflow: "ffmpeg-pin-refresh.yml", job: "refresh"}:     {name: "Refresh the FFmpeg pin", runsOn: "ubuntu-24.04", timeoutMinutes: 120},
		{workflow: "rust-maintenance.yml", job: "supply-chain"}:  {name: "Advisories, licences, and sources", runsOn: "ubuntu-24.04", timeoutMinutes: 20},
		{workflow: "rust-maintenance.yml", job: "fuzz"}:          {name: "Bounded protocol and decoder fuzz", runsOn: "ubuntu-24.04", timeoutMinutes: 80},
		{workflow: "visual-baselines.yml", job: "resolve"}:       {name: "Resolve the pull request's branch", runsOn: "ubuntu-latest", timeoutMinutes: 5},
		{workflow: "visual-baselines.yml", job: "render"}:        {name: "Render on the pull request's branch", runsOn: "ubuntu-latest", needs: "resolve", timeoutMinutes: 70},
		{workflow: "visual-baselines.yml", job: "commit"}:        {name: "Commit the changed baselines", runsOn: "ubuntu-latest", needsList: []string{"resolve", "render"}, timeoutMinutes: 10},
		{workflow: "visual-baselines.yml", job: "release"}:       {name: "Release the checks held on the new head", runsOn: "ubuntu-latest", needsList: []string{"resolve", "commit"}, timeoutMinutes: 10},
		{workflow: "visual-baselines-render.yml", job: "render"}: {name: "Render the visual and e2e baselines", runsOn: "ubuntu-latest", timeoutMinutes: 60},
	}
}

func verifyWorkflowJobContextAuthority(workflowName, jobName string, job *yaml.Node) error {
	want, ok := workflowAuthorityCatalog().jobContexts[workflowJobContextKey{workflow: workflowName, job: jobName}]
	if !ok {
		return fmt.Errorf("workflow %s job %s has no declarative execution-context authority", workflowName, jobName)
	}
	label := fmt.Sprintf("workflow %s job %s", workflowName, jobName)
	for key, value := range map[string]string{"name": want.name, "runs-on": want.runsOn} {
		if err := verifyExactOptionalScalar(job, key, value, label); err != nil {
			return err
		}
	}
	if err := verifyWorkflowNeeds(job, want, label); err != nil {
		return err
	}
	if err := verifyExactOptionalInteger(job, "timeout-minutes", want.timeoutMinutes, label); err != nil {
		return err
	}
	if err := verifyWorkflowEnvironment(job, want, label); err != nil {
		return err
	}
	return verifyWorkflowStrategy(job, want.strategy, label)
}

func verifyExactOptionalScalar(scope *yaml.Node, key, want, label string) error {
	got, present := mappingValue(scope, key)
	if want == "" {
		if present {
			return fmt.Errorf("%s must not set %s", label, key)
		}
		return nil
	}
	if !present || got.Kind != yaml.ScalarNode || got.Tag != "!!str" || got.Value != want {
		return fmt.Errorf("%s %s differs from its source-bound authority", label, key)
	}
	return nil
}

func verifyExactOptionalInteger(scope *yaml.Node, key string, want int, label string) error {
	got, present := mappingValue(scope, key)
	if want == 0 {
		if present {
			return fmt.Errorf("%s must not set %s", label, key)
		}
		return nil
	}
	if !present || got.Kind != yaml.ScalarNode || got.Tag != "!!int" {
		return fmt.Errorf("%s %s differs from its source-bound authority", label, key)
	}
	value, err := strconv.Atoi(got.Value)
	if err != nil || value != want {
		return fmt.Errorf("%s %s differs from its source-bound authority", label, key)
	}
	return nil
}

func verifyWorkflowNeeds(job *yaml.Node, want workflowJobContextAuthority, label string) error {
	got, present := mappingValue(job, "needs")
	if want.needs == "" && len(want.needsList) == 0 {
		if present {
			return fmt.Errorf("%s must not set needs", label)
		}
		return nil
	}
	if want.needs != "" {
		if !present || got.Kind != yaml.ScalarNode || got.Tag != "!!str" || got.Value != want.needs {
			return fmt.Errorf("%s needs differs from its source-bound authority", label)
		}
		return nil
	}
	if !present || got.Kind != yaml.SequenceNode || len(got.Content) != len(want.needsList) {
		return fmt.Errorf("%s needs differs from its source-bound authority", label)
	}
	for index, dependency := range got.Content {
		if dependency.Kind != yaml.ScalarNode || dependency.Tag != "!!str" || dependency.Value != want.needsList[index] {
			return fmt.Errorf("%s needs differs from its source-bound authority", label)
		}
	}
	return nil
}

func verifyWorkflowEnvironment(job *yaml.Node, want workflowJobContextAuthority, label string) error {
	got, present := mappingValue(job, "environment")
	if want.environmentName == "" {
		if present {
			return fmt.Errorf("%s must not set environment", label)
		}
		return nil
	}
	if want.environmentURL == "" {
		if !present || got.Kind != yaml.ScalarNode || got.Tag != "!!str" || got.Value != want.environmentName {
			return fmt.Errorf("%s environment differs from its source-bound authority", label)
		}
		return nil
	}
	if !present || got.Kind != yaml.MappingNode || !mappingHasOnlyKeys(got, "name", "url") {
		return fmt.Errorf("%s environment differs from its source-bound authority", label)
	}
	for key, value := range map[string]string{"name": want.environmentName, "url": want.environmentURL} {
		entry, ok := mappingValue(got, key)
		if !ok || entry.Kind != yaml.ScalarNode || entry.Tag != "!!str" || entry.Value != value {
			return fmt.Errorf("%s environment differs from its source-bound authority", label)
		}
	}
	return nil
}

func verifyWorkflowStrategy(job *yaml.Node, want *workflowStrategyAuthority, label string) error {
	strategy, present := mappingValue(job, "strategy")
	if want == nil {
		if present {
			return fmt.Errorf("%s must not set strategy", label)
		}
		return nil
	}
	if !present || strategy.Kind != yaml.MappingNode || !mappingHasOnlyKeys(strategy, "fail-fast", "matrix") {
		return fmt.Errorf("%s strategy differs from its source-bound authority", label)
	}
	failFast, ok := mappingValue(strategy, "fail-fast")
	if !ok || failFast.Kind != yaml.ScalarNode || failFast.Tag != "!!bool" || failFast.Value != "false" {
		return fmt.Errorf("%s strategy fail-fast differs from its source-bound authority", label)
	}
	matrix, ok := mappingValue(strategy, "matrix")
	if !ok || matrix.Kind != yaml.MappingNode {
		return fmt.Errorf("%s matrix differs from its source-bound authority", label)
	}
	if want.appsFrom != "" {
		apps, ok := mappingValue(matrix, "app")
		if !mappingHasOnlyKeys(matrix, "app") || !ok || apps.Kind != yaml.ScalarNode || apps.Tag != "!!str" || apps.Value != want.appsFrom {
			return fmt.Errorf("%s matrix apps differ from their source-bound authority", label)
		}
		return nil
	}
	if len(want.shards) > 0 {
		if !mappingHasOnlyKeys(matrix, "shard") {
			return fmt.Errorf("%s matrix differs from its source-bound authority", label)
		}
		return verifyWorkflowShards(matrix, want.shards, label)
	}
	if len(want.lanes) > 0 {
		if !mappingHasOnlyKeys(matrix, "lane") {
			return fmt.Errorf("%s matrix differs from its source-bound authority", label)
		}
		return verifyWorkflowLanes(matrix, want.lanes, label)
	}
	if !mappingHasOnlyKeys(matrix, "include") {
		return fmt.Errorf("%s matrix differs from its source-bound authority", label)
	}
	return verifyWorkflowMatrixInclude(matrix, want.include, label)
}

func verifyWorkflowLanes(matrix *yaml.Node, want []string, label string) error {
	lanes, ok := mappingValue(matrix, "lane")
	if !ok || lanes.Kind != yaml.SequenceNode || len(lanes.Content) != len(want) {
		return fmt.Errorf("%s matrix lanes differ from their source-bound authority", label)
	}
	got := make([]string, len(lanes.Content))
	for index, lane := range lanes.Content {
		if lane.Kind != yaml.ScalarNode || lane.Tag != "!!str" {
			return fmt.Errorf("%s matrix lanes must be strings", label)
		}
		got[index] = lane.Value
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("%s matrix lanes differ from their source-bound authority", label)
	}
	return nil
}

func verifyWorkflowShards(matrix *yaml.Node, want []int, label string) error {
	shards, ok := mappingValue(matrix, "shard")
	if !ok || shards.Kind != yaml.SequenceNode || len(shards.Content) != len(want) {
		return fmt.Errorf("%s matrix shards differ from their source-bound authority", label)
	}
	got := make([]int, len(shards.Content))
	for index, shard := range shards.Content {
		value, err := strconv.Atoi(shard.Value)
		if shard.Kind != yaml.ScalarNode || shard.Tag != "!!int" || err != nil {
			return fmt.Errorf("%s matrix shards must be integers", label)
		}
		got[index] = value
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("%s matrix shards differ from their source-bound authority", label)
	}
	return nil
}

func verifyWorkflowMatrixInclude(matrix *yaml.Node, want []workflowMatrixEntryAuthority, label string) error {
	include, ok := mappingValue(matrix, "include")
	if !ok || include.Kind != yaml.SequenceNode || len(include.Content) != len(want) {
		return fmt.Errorf("%s matrix include differs from its source-bound authority", label)
	}
	for index, entry := range include.Content {
		keys := []string{"platform", "runner"}
		if want[index].arch != "" {
			keys = append(keys, "arch")
		}
		if entry.Kind != yaml.MappingNode || !mappingHasOnlyKeys(entry, keys...) {
			return fmt.Errorf("%s matrix include entry %d differs from its source-bound authority", label, index+1)
		}
		platform, platformOK := mappingValue(entry, "platform")
		runner, runnerOK := mappingValue(entry, "runner")
		if !platformOK || !runnerOK || platform.Kind != yaml.ScalarNode || platform.Tag != "!!str" || runner.Kind != yaml.ScalarNode || runner.Tag != "!!str" ||
			platform.Value != want[index].platform || runner.Value != want[index].runner {
			return fmt.Errorf("%s matrix include entry %d differs from its source-bound authority", label, index+1)
		}
		if want[index].arch != "" {
			arch, ok := mappingValue(entry, "arch")
			if !ok || arch.Kind != yaml.ScalarNode || arch.Tag != "!!str" || arch.Value != want[index].arch {
				return fmt.Errorf("%s matrix include entry %d differs from its source-bound authority", label, index+1)
			}
		}
	}
	return nil
}

func mappingHasOnlyKeys(mapping *yaml.Node, keys ...string) bool {
	if mapping == nil || mapping.Kind != yaml.MappingNode || len(mapping.Content) != len(keys)*2 {
		return false
	}
	want := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		want[key] = struct{}{}
	}
	for index := 0; index < len(mapping.Content); index += 2 {
		if _, ok := want[mapping.Content[index].Value]; !ok {
			return false
		}
	}
	return true
}
