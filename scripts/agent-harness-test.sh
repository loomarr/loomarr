#!/usr/bin/env sh

set -eu

SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)"
TMP="$(mktemp -d)"
TMP="$(CDPATH='' cd -- "$TMP" && pwd -P)"
pids=
collision_a=
collision_b=
# shellcheck disable=SC2154 # pid is the loop variable inside the trap evaluated at exit.
trap 'for pid in $pids; do kill "$pid" 2>/dev/null || true; done; rm -rf "$TMP" "$TMP-wt" "$TMP-third" "$TMP-fourth" "$TMP-fifth"; [ -z "$collision_a" ] || rm -rf "$collision_a"; [ -z "$collision_b" ] || rm -rf "$collision_b"' EXIT INT TERM

step() {
	echo "agent-harness-test: $*"
}

step 'single verification interface'
project_root="$SCRIPT_DIR/.."
fast_verify="$(make -C "$project_root" -n verify BASE=origin/main)"
compat_verify="$(make -C "$project_root" -n agent-verify BASE=origin/main)"
[ "$fast_verify" = "$compat_verify" ] || {
	echo 'agent-harness-test: agent-verify does not delegate exactly to verify' >&2
	exit 1
}
all_verify="$(make -C "$project_root" -n verify SCOPE=all)"
printf '%s\n' "$all_verify" | grep -q './scripts/agent.sh verify-all'
affected_tests="$(make -C "$project_root" -n test-affected BASE=origin/main)"
printf '%s\n' "$affected_tests" | grep -q './scripts/test-affected.sh'
if make -C "$project_root" verify SCOPE=invalid >/dev/null 2>&1; then
	echo 'agent-harness-test: invalid verification scope silently selected a gate' >&2
	exit 1
fi
if make -C "$project_root" -n check >/dev/null 2>&1; then
	echo 'agent-harness-test: retired make check target is still callable' >&2
	exit 1
fi

wait_for_repo_pid() {
	expected_pid="$1"
	comm="$2"
	root="$3"
	got=
	attempt=0
	while [ "$attempt" -lt 40 ]; do
		got="$(repo_pids_by_comm "$comm" "$root")"
		[ "$got" = "$expected_pid" ] && return 0
		attempt=$((attempt + 1))
		sleep 0.05
	done
	echo "agent-harness-test: process ownership for $root = [$got], want [$expected_pid]" >&2
	return 1
}

step 'environment isolation'
git -C "$TMP" init -q
git -C "$TMP" config user.email test@example.invalid
git -C "$TMP" config user.name 'Harness Test'
printf 'fixture\n' > "$TMP/fixture"
git -C "$TMP" add fixture
git -C "$TMP" commit -qm fixture
git -C "$TMP" worktree add -q "$TMP-wt" -b secondary

primary="$(LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/dev-env.sh" show)"
printf '%s\n' "$primary" | grep -q 'http://localhost:8080'
printf '%s\n' "$primary" | grep -q 'http://localhost:5173'
printf '%s\n' "$primary" | grep -q 'prometheus.*http://localhost:9090'
printf '%s\n' "$primary" | grep -q 'grafana.*http://localhost:3000'

secondary="$(LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/dev-env.sh" show)"
printf '%s\n' "$secondary" | grep -q 'database override.*\.agent-data/loomarr.db'
printf '%s\n' "$secondary" | grep -q 'images override.*\.agent-data/images'
printf '%s\n' "$secondary" | grep -q 'public URL override.*http://localhost:'
secondary_exports="$(LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/dev-env.sh" export)"
printf '%s\n' "$secondary_exports" | grep -q "LOOMARR_AGENT_IMAGES_DIR=.*\.agent-data/images"
printf '%s\n' "$secondary_exports" | grep -q "LOOMARR_AGENT_DIAGNOSTICS_DIR=.*\.agent-data/diagnostics"
printf '%s\n' "$secondary_exports" | grep -q "LOOMARR_AGENT_PUBLIC_URL=.*http://localhost:"
printf '%s\n' "$secondary_exports" | grep -q "LOOMARR_AGENT_DEV_LOGIN='1'"
printf '%s\n' "$secondary_exports" | grep -q "LOOMARR_AGENT_ENCRYPTION_KEY_FILE=.*\.agent-data/encryption.key"
printf '%s\n' "$secondary_exports" | grep -q "OBSERVABILITY_COMPOSE_PROJECT_NAME='loomarr-.*-observability'"
secondary_backend_port="$(printf '%s\n' "$secondary_exports" | sed -n "s/export LOOMARR_DEV_PORT='\([0-9][0-9]*\)'/\1/p")"
secondary_prometheus_port="$(printf '%s\n' "$secondary_exports" | sed -n "s/export PROMETHEUS_DEV_PORT='\([0-9][0-9]*\)'/\1/p")"
secondary_grafana_port="$(printf '%s\n' "$secondary_exports" | sed -n "s/export GRAFANA_DEV_PORT='\([0-9][0-9]*\)'/\1/p")"
[ "$secondary_backend_port" != "$secondary_prometheus_port" ]
[ "$secondary_backend_port" != "$secondary_grafana_port" ]
[ "$secondary_prometheus_port" != "$secondary_grafana_port" ]
if printf '%s\n' "$(LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/dev-env.sh" export)" | grep -q "LOOMARR_AGENT_DEV_LOGIN='1'"; then
	echo 'agent-harness-test: primary worktree enabled automatic dev login' >&2
	exit 1
fi
grep -q 'IMAGES_DIR=.*LOOMARR_AGENT_IMAGES_DIR' "$SCRIPT_DIR/../.air.toml"
grep -q 'DIAGNOSTICS_DIR=.*LOOMARR_AGENT_DIAGNOSTICS_DIR' "$SCRIPT_DIR/../.air.toml"
grep -q 'SERVER_PUBLIC_URL=.*LOOMARR_AGENT_PUBLIC_URL' "$SCRIPT_DIR/../.air.toml"
grep -q 'LOOMARR_DEV_LOGIN=.*LOOMARR_AGENT_DEV_LOGIN' "$SCRIPT_DIR/../.air.toml"
grep -q 'LOOMARR_ENCRYPTION_KEY_FILE=.*LOOMARR_AGENT_ENCRYPTION_KEY_FILE' "$SCRIPT_DIR/../.air.toml"
grep -q 'LOOMARR_TMDB_BASE_URL=.*LOOMARR_AGENT_TMDB_BASE_URL' "$SCRIPT_DIR/../.air.toml"
# The dev backend runs the release image worker production ships: a debug one is ~25x slower and
# made every lane scan profile measure the worker. An explicit LOOMARR_IMAGE_WORKER still wins.
# shellcheck disable=SC2016 # .air.toml holds a literal $PWD
if ! grep -qF 'cargo build --release --locked -p loomarr-image' "$SCRIPT_DIR/../.air.toml" ||
	! grep -qF 'LOOMARR_IMAGE_WORKER:=$PWD/target/release/loomarr-image' "$SCRIPT_DIR/../.air.toml" ||
	grep -qF 'target/debug/loomarr-image' "$SCRIPT_DIR/../.air.toml"; then
	echo 'agent-harness-test: the dev backend runs the debug image worker' >&2
	exit 1
fi
# #1941: only a lane with a generated demo library points TMDB at its stand-in; the primary never
# does, and an explicit empty override sends the demo lane back to the real TMDB.
printf '%s\n' "$secondary_exports" | grep -q "LOOMARR_AGENT_TMDB_BASE_URL=''"
mkdir -p "$TMP-wt/.agent-data/demo-library" "$TMP/.agent-data/demo-library"
LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/dev-env.sh" export | grep -q "LOOMARR_AGENT_TMDB_BASE_URL='http://127.0.0.1:22[0-9]*/tmdb/3'"
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/dev-env.sh" export | grep -q "LOOMARR_AGENT_TMDB_BASE_URL=''"
LOOMARR_REPO_ROOT="$TMP-wt" LOOMARR_AGENT_TMDB_BASE_URL='' "$SCRIPT_DIR/dev-env.sh" export | grep -q "LOOMARR_AGENT_TMDB_BASE_URL=''"
rm -rf "$TMP-wt/.agent-data/demo-library" "$TMP/.agent-data/demo-library"
if printf '%s\n' "$secondary" | grep -q 'http://localhost:8080'; then
	echo 'agent-harness-test: secondary worktree reused the primary backend port' >&2
	exit 1
fi

overridden="$(LOOMARR_REPO_ROOT="$TMP-wt" LOOMARR_DEV_PORT=23456 "$SCRIPT_DIR/dev-env.sh" show)"
printf '%s\n' "$overridden" | grep -q 'http://localhost:23456'

step 'doctor checks runtime prerequisites'
mkdir -p "$TMP/doctor-bin"
printf '%s\n' '#!/usr/bin/env sh' 'echo "go version go1.27.0 darwin/arm64"' > "$TMP/doctor-bin/go"
rust_pin=$(sed -n 's/^channel *= *"\(.*\)"/\1/p' "$SCRIPT_DIR/../rust-toolchain.toml")
printf '%s\n' '#!/usr/bin/env sh' "echo 'rustc $rust_pin (fixture)'" > "$TMP/doctor-bin/rustc"
printf '%s\n' '#!/usr/bin/env sh' "echo 'cargo $rust_pin (fixture)'" > "$TMP/doctor-bin/cargo"
node_pin=$(cat "$SCRIPT_DIR/../.node-version")
# shellcheck disable=SC2016 # The generated fixture expands its own first argument.
printf '%s\n' '#!/usr/bin/env sh' 'case "${1:-}" in -p) echo '"${node_pin%%.*}"' ;; *) echo v'"$node_pin"' ;; esac' > "$TMP/doctor-bin/node"
printf '%s\n' '#!/usr/bin/env sh' 'echo 11.13.1' > "$TMP/doctor-bin/pnpm"
printf '%s\n' '#!/usr/bin/env sh' 'echo "GNU Make 4.4.1"' > "$TMP/doctor-bin/make"
printf '%s\n' '#!/usr/bin/env sh' 'echo "ShellCheck - shell script analysis tool"' > "$TMP/doctor-bin/shellcheck"
printf '%s\n' '#!/usr/bin/env sh' 'echo "ffmpeg version fixture"' > "$TMP/doctor-bin/ffmpeg"
# shellcheck disable=SC2016 # DOCTOR_DOCKER_READY expands inside the generated fixture.
printf '%s\n' '#!/usr/bin/env sh' 'case "${1:-}" in --version) echo "Docker version fixture" ;; info) [ "${DOCTOR_DOCKER_READY:-0}" = 1 ] ;; *) exit 0 ;; esac' > "$TMP/doctor-bin/docker"
chmod +x "$TMP/doctor-bin/"*
# Only the doctor's shell utilities may resolve outside its fixture tools. Including /usr/bin
# would let an installed ffprobe satisfy the missing-tool negative and fail on healthy hosts.
for utility in sh dirname sed head cut git grep awk du wc tr cksum basename cat; do
	ln -s "$(command -v "$utility")" "$TMP/doctor-bin/$utility"
done
# uname is a fixture so every host, a Mac included, takes the Linux path unless a case sets FIXTURE_OS.
# shellcheck disable=SC2016 # The generated fixture expands its own arguments.
printf '%s\n' '#!/usr/bin/env sh' 'case "${1:-}" in -m) echo arm64 ;; *) echo "${FIXTURE_OS:-Linux}" ;; esac' > "$TMP/doctor-bin/uname"
chmod +x "$TMP/doctor-bin/uname"
doctor_path="$TMP/doctor-bin"
if PATH="$doctor_path" DOCTOR_DOCKER_READY=1 LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" doctor >/dev/null 2>&1; then
	echo 'agent-harness-test: doctor accepted a missing ffprobe' >&2
	exit 1
fi
printf '%s\n' '#!/usr/bin/env sh' 'echo "ffprobe version fixture"' > "$TMP/doctor-bin/ffprobe"
chmod +x "$TMP/doctor-bin/ffprobe"
printf '%s\n' '#!/usr/bin/env sh' 'echo "go version go1.26.0 darwin/arm64"' > "$TMP/doctor-bin/go"
if PATH="$doctor_path" DOCTOR_DOCKER_READY=1 LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" doctor >/dev/null 2>&1; then
	echo 'agent-harness-test: doctor accepted Go 1.26' >&2
	exit 1
fi
printf '%s\n' '#!/usr/bin/env sh' 'echo "go version go1.27.0 darwin/arm64"' > "$TMP/doctor-bin/go"
if PATH="$doctor_path" LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" doctor >/dev/null 2>&1; then
	echo 'agent-harness-test: doctor accepted an unavailable Docker daemon' >&2
	exit 1
fi
PATH="$doctor_path" DOCTOR_DOCKER_READY=1 LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" doctor >/dev/null
printf '%s\n' '#!/usr/bin/env sh' 'echo "rustc 1.0.0 (fixture)"' > "$TMP/doctor-bin/rustc"
if out="$(PATH="$doctor_path" DOCTOR_DOCKER_READY=1 LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" doctor 2>&1)" ||
	! printf '%s\n' "$out" | grep -qF "ERROR: Rust $rust_pin is required"; then
	echo 'agent-harness-test: doctor accepted a Rust other than the pinned toolchain' >&2
	exit 1
fi
printf '%s\n' '#!/usr/bin/env sh' "echo 'rustc $rust_pin (fixture)'" > "$TMP/doctor-bin/rustc"
# shellcheck disable=SC2016 # The generated fixture expands its own first argument.
printf '%s\n' '#!/usr/bin/env sh' 'case "${1:-}" in -p) echo 22 ;; *) echo v22.23.4 ;; esac' > "$TMP/doctor-bin/node"
if out="$(PATH="$doctor_path" DOCTOR_DOCKER_READY=1 LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" doctor 2>&1)" ||
	! printf '%s\n' "$out" | grep -qF "ERROR: Node ${node_pin%%.*} is required"; then
	echo 'agent-harness-test: doctor accepted a Node major other than .node-version' >&2
	exit 1
fi
# shellcheck disable=SC2016 # The generated fixture expands its own first argument.
printf '%s\n' '#!/usr/bin/env sh' 'case "${1:-}" in -p) echo '"${node_pin%%.*}"' ;; *) echo v'"$node_pin"' ;; esac' > "$TMP/doctor-bin/node"

step 'doctor checks the pinned macOS ffmpeg'
pinned="$TMP/.tools/ffmpeg/bin"
# pinned_tool NAME VERSION [FILTER] writes a double that reports a version and one filter.
pinned_tool() {
	printf '%s\n' '#!/usr/bin/env sh' \
		"case \"\$*\" in *-filters*) echo ' T. ${3:-scale} V->V' ;; *) echo '$1 version $2-https://fixture' ;; esac" > "$pinned/$1"
	chmod +x "$pinned/$1"
}
# rejects_pinned REASON expects doctor to fail on a Mac, naming the reason and the fix.
rejects_pinned() {
	if out="$(PATH="$doctor_path" FIXTURE_OS=Darwin DOCTOR_DOCKER_READY=1 LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" doctor 2>&1)"; then
		echo "agent-harness-test: doctor accepted a pinned ffmpeg that $1" >&2
		exit 1
	fi
	printf '%s\n' "$out" | grep -q "pinned ffmpeg: .*$1.*run make bootstrap" || {
		echo "agent-harness-test: doctor did not name the problem and fix for: $1" >&2
		exit 1
	}
}
rejects_pinned 'is missing'
mkdir -p "$pinned"
pinned_tool ffmpeg 9.1 drawtext
pinned_tool ffprobe 9.0.2
rejects_pinned 'is version 9.1, not 9.0.2'
pinned_tool ffmpeg 9.0.2
rejects_pinned 'has no drawtext filter'
pinned_tool ffmpeg 9.0.2 drawtext
# The same build recorded against an earlier pin.
echo 'https://fixture/old old old' > "$pinned/.pins"
rejects_pinned 'was not installed from the current pins'
grep -v '^#' "$SCRIPT_DIR/macos-ffmpeg.pins" > "$pinned/.pins"
PATH="$doctor_path" FIXTURE_OS=Darwin DOCTOR_DOCKER_READY=1 LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" doctor >/dev/null
rm -rf "$TMP/.tools"

step 'secondary dev identity'
mkdir -p "$TMP/fake-bin"
# shellcheck disable=SC2016 # BOOTSTRAP_LOG expands inside the generated fixture.
printf '%s\n' '#!/usr/bin/env sh' 'echo "$PWD|$*" >> "$BOOTSTRAP_LOG"' > "$TMP/fake-bin/go"
# shellcheck disable=SC2016 # BOOTSTRAP_LOG expands inside the generated fixture.
printf '%s\n' '#!/usr/bin/env sh' 'echo "cargo $*" >> "$BOOTSTRAP_LOG"' > "$TMP/fake-bin/cargo"
chmod +x "$TMP/fake-bin/go" "$TMP/fake-bin/cargo"
# Bootstrap downloads ffmpeg on a Mac; the fixture uname keeps these runs on the Linux path.
cp "$TMP/doctor-bin/uname" "$TMP/fake-bin/uname"
bootstrap_log="$TMP/bootstrap-runs"
PATH="$TMP/fake-bin:$PATH" BOOTSTRAP_LOG="$bootstrap_log" BOOTSTRAP_SKIP_FE=1 \
	LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/agent.sh" bootstrap >/dev/null
grep -q 'cargo build --locked -p loomarr-image' "$bootstrap_log"
grep -q 'run ./cmd/dev-bootstrap' "$bootstrap_log"
if ! grep -Fqx "$TMP-wt|run ./cmd/dev-bootstrap" "$bootstrap_log"; then
	echo 'agent-harness-test: dev-bootstrap did not run from the selected worktree' >&2
	exit 1
fi
: > "$bootstrap_log"
PATH="$TMP/fake-bin:$PATH" BOOTSTRAP_LOG="$bootstrap_log" BOOTSTRAP_SKIP_FE=1 AGENT_DEV_IDENTITY=0 \
	LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/agent.sh" bootstrap >/dev/null
grep -q 'cargo build --locked -p loomarr-image' "$bootstrap_log"
if grep -q 'run ./cmd/dev-bootstrap' "$bootstrap_log"; then
	echo 'agent-harness-test: disabled dev identity still ran dev-bootstrap' >&2
	exit 1
fi

step 'bootstrap installs the pinned macOS ffmpeg'
# shellcheck disable=SC2016 # The generated fixtures expand their own arguments.
printf '%s\n' '#!/usr/bin/env sh' 'while [ $# -gt 1 ]; do [ "$1" != --output ] || out="$2"; shift; done' \
	'echo "curl $1" >> "$BOOTSTRAP_LOG"; echo fixture > "$out"' > "$TMP/fake-bin/curl"
# shellcheck disable=SC2016
printf '%s\n' '#!/usr/bin/env sh' 'tool="$(basename "$2" .zip)"' \
	'{ echo "#!/usr/bin/env sh"; echo "case \"\$*\" in *-filters*) echo drawtext ;; *) echo $tool version 9.0.2-fixture ;; esac"; } > "$4/$tool"' > "$TMP/fake-bin/unzip"
chmod +x "$TMP/fake-bin/curl" "$TMP/fake-bin/unzip"
mac_bootstrap() {
	: > "$bootstrap_log"
	PATH="$TMP/fake-bin:$PATH" FIXTURE_OS="$1" BOOTSTRAP_LOG="$bootstrap_log" BOOTSTRAP_SKIP_FE=1 AGENT_DEV_IDENTITY=0 \
		GITHUB_PATH='' LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/agent.sh" bootstrap >/dev/null 2>"$TMP/bootstrap-stderr"
}
installed="$TMP-wt/.tools/ffmpeg/bin"
# The real shasum rejects the fixture download. Bootstrap carries on, and says how to fix it.
mac_bootstrap Darwin
grep -q '^cargo build' "$bootstrap_log"
if ! grep -q 'WARNING: the pinned ffmpeg was not installed.*make bootstrap' "$TMP/bootstrap-stderr" ||
	[ -e "$installed/ffmpeg" ] || [ -e "$installed/.pins" ]; then
	echo 'agent-harness-test: a failed digest was installed or not reported' >&2
	exit 1
fi
# A failed fetch leaves an earlier build, and its record, exactly as they were.
echo old-build > "$installed/ffmpeg"
echo old-pins > "$installed/.pins"
mac_bootstrap Darwin
if [ "$(cat "$installed/ffmpeg" "$installed/.pins")" != "$(printf 'old-build\nold-pins')" ] ||
	[ -n "$(find "$installed" -name '.stage.*')" ]; then
	echo 'agent-harness-test: a failed fetch disturbed the installed ffmpeg' >&2
	exit 1
fi
# ffmpeg downloads and ffprobe fails: neither may be installed.
# shellcheck disable=SC2016
printf '%s\n' '#!/usr/bin/env sh' 'read -r _ file; case "$file" in */ffprobe.zip) exit 1 ;; esac' > "$TMP/fake-bin/shasum"
chmod +x "$TMP/fake-bin/shasum"
mac_bootstrap Darwin
if [ "$(cat "$installed/ffmpeg" "$installed/.pins")" != "$(printf 'old-build\nold-pins')" ] || [ -e "$installed/ffprobe" ]; then
	echo 'agent-harness-test: a partial fetch left a mixed ffmpeg build' >&2
	exit 1
fi
printf '%s\n' '#!/usr/bin/env sh' 'cat >/dev/null' > "$TMP/fake-bin/shasum"
mac_bootstrap Darwin
grep -q '^curl https://ffmpeg.martin-riedl.de/.*_9\.0\.2/ffmpeg\.zip$' "$bootstrap_log"
grep -q '^curl https://ffmpeg.martin-riedl.de/.*_9\.0\.2/ffprobe\.zip$' "$bootstrap_log"
"$SCRIPT_DIR/macos-ffmpeg.sh" --check "$TMP-wt/.tools/ffmpeg/bin"
mac_bootstrap Darwin
if grep -q '^curl ' "$bootstrap_log"; then
	echo 'agent-harness-test: bootstrap downloaded an ffmpeg it already had' >&2
	exit 1
fi
rm -rf "$TMP-wt/.tools"
mac_bootstrap Linux
if grep -q '^curl ' "$bootstrap_log" || [ -e "$TMP-wt/.tools" ]; then
	echo 'agent-harness-test: bootstrap fetched the macOS ffmpeg on Linux' >&2
	exit 1
fi
rm -f "$TMP/fake-bin/go" "$TMP/fake-bin/cargo" "$TMP/fake-bin/uname" "$TMP/fake-bin/curl" "$TMP/fake-bin/unzip" "$TMP/fake-bin/shasum"

step 'claims and port conflicts'
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" start first openapi-client >/dev/null
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" status | grep 'first.*openapi-client' >/dev/null
if LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/agent.sh" start first visual-baselines >/dev/null 2>&1; then
	echo 'agent-harness-test: duplicate task was accepted' >&2
	exit 1
fi
if LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/agent.sh" start second visual-baselines missing-task >/dev/null 2>&1; then
	echo 'agent-harness-test: inactive dependency was accepted' >&2
	exit 1
fi
if LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/agent.sh" start second openapi-client >/dev/null 2>&1; then
	echo 'agent-harness-test: conflicting claim was accepted' >&2
	exit 1
fi
if LOOMARR_DEV_PORT=8080 LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/agent.sh" start second visual-baselines >/dev/null 2>&1; then
	echo 'agent-harness-test: conflicting runtime port was accepted' >&2
	exit 1
fi
LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/agent.sh" start second visual-baselines >/dev/null
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" stop >/dev/null
LOOMARR_REPO_ROOT="$TMP-wt" "$SCRIPT_DIR/agent.sh" stop >/dev/null

# Two worktrees that share the legacy path-checksum slot must both register, even when their
# starts race. Their final allocation remains stable when the worktree resolves its environment
# again after registration.
step 'collision-safe atomic port allocation'
collision_pair="$(
	i=1
	while [ "$i" -le 901 ]; do
		path="$TMP-collision-$i"
		slot="$(printf '%s' "$path" | cksum | awk '{print $1 % 900 + 1}')"
		printf '%s\t%s\n' "$slot" "$path"
		i=$((i + 1))
	done | sort -n | awk '$1 == previous { print previous_path; print $2; exit } { previous=$1; previous_path=$2 }'
)"
collision_a="$(printf '%s\n' "$collision_pair" | sed -n '1p')"
collision_b="$(printf '%s\n' "$collision_pair" | sed -n '2p')"
if [ -z "$collision_a" ] || [ -z "$collision_b" ]; then
	echo 'agent-harness-test: could not construct a legacy checksum collision' >&2
	exit 1
fi
git -C "$TMP" worktree add -q "$collision_a" -b collision-a
git -C "$TMP" worktree add -q "$collision_b" -b collision-b

a_output="$TMP/collision-a.out"
b_output="$TMP/collision-b.out"
(LOOMARR_REPO_ROOT="$collision_a" "$SCRIPT_DIR/agent.sh" start collision-a-task collision-a-claim >"$a_output" 2>&1) & a_pid=$!
(LOOMARR_REPO_ROOT="$collision_b" "$SCRIPT_DIR/agent.sh" start collision-b-task collision-b-claim >"$b_output" 2>&1) & b_pid=$!
pids="$pids $a_pid $b_pid"
a_status=0
b_status=0
wait "$a_pid" || a_status=$?
wait "$b_pid" || b_status=$?
if [ "$a_status" -ne 0 ] || [ "$b_status" -ne 0 ]; then
	cat "$a_output" "$b_output" >&2
	echo "agent-harness-test: colliding concurrent starts failed ($a_status, $b_status)" >&2
	exit 1
fi

a_exports="$(LOOMARR_REPO_ROOT="$collision_a" "$SCRIPT_DIR/dev-env.sh" export)"
b_exports="$(LOOMARR_REPO_ROOT="$collision_b" "$SCRIPT_DIR/dev-env.sh" export)"
[ "$a_exports" = "$(LOOMARR_REPO_ROOT="$collision_a" "$SCRIPT_DIR/dev-env.sh" export)" ]
for name in LOOMARR_DEV_PORT LOOMARR_FE_PORT LOOMARR_STORYBOOK_PORT TUNARR_DEV_PORT; do
	a_port="$(printf '%s\n' "$a_exports" | sed -n "s/export $name='\([0-9][0-9]*\)'/\1/p")"
	b_port="$(printf '%s\n' "$b_exports" | sed -n "s/export $name='\([0-9][0-9]*\)'/\1/p")"
	if [ -z "$a_port" ] || [ -z "$b_port" ] || [ "$a_port" = "$b_port" ]; then
		echo "agent-harness-test: colliding worktrees share $name=$a_port" >&2
		exit 1
	fi
done
LOOMARR_REPO_ROOT="$collision_a" "$SCRIPT_DIR/agent.sh" stop >/dev/null
LOOMARR_REPO_ROOT="$collision_b" "$SCRIPT_DIR/agent.sh" stop >/dev/null
git -C "$TMP" worktree remove "$collision_a"
git -C "$TMP" worktree remove "$collision_b"

# A killed writer cannot leave every future agent waiting on an ownerless registry lock.
step 'abandoned registry lock recovery'
state_dir="$(git -C "$TMP" rev-parse --path-format=absolute --git-common-dir)/loomarr-agents"
printf 'pid=999999\ncreated=1\n' > "$state_dir/lock"
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" start after-stale-lock agent-contract >/dev/null
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" stop >/dev/null
: > "$state_dir/lock"
touch -t 197001010000 "$state_dir/lock"
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" start after-ownerless-lock agent-contract >/dev/null
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" stop >/dev/null
# A lock directory left by the mkdir-based version is recovered the same way.
mkdir -p "$state_dir/lock"
touch -t 197001010000 "$state_dir/lock"
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" start after-legacy-lock-dir agent-contract >/dev/null
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" stop >/dev/null
[ ! -e "$state_dir/lock" ] || { echo "agent-harness-test: registry lock left behind" >&2; exit 1; }

# Leases can be extended explicitly, and abandoned entries can be pruned without touching worktrees.
step 'lease renewal and pruning'
AGENT_LEASE_HOURS=1 LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" start renewable agent-contract >/dev/null
session_id="$(printf '%s' "$TMP" | cksum | awk '{print $1}')"
session_path="$(git -C "$TMP" rev-parse --path-format=absolute --git-common-dir)/loomarr-agents/sessions/$session_id"
old_expiry="$(sed -n 's/^expires=//p' "$session_path")"
AGENT_LEASE_HOURS=2 LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" renew >/dev/null
new_expiry="$(sed -n 's/^expires=//p' "$session_path")"
[ "$new_expiry" -gt "$old_expiry" ]
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" stop >/dev/null

AGENT_LEASE_HOURS=0 LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" start abandoned agent-contract >/dev/null
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" prune | grep -q 'removed 1 expired session'
if LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" status | grep abandoned >/dev/null; then
	echo 'agent-harness-test: prune retained an expired session' >&2
	exit 1
fi

# One clean-commit baseline is shared through the common Git directory.
step 'shared baseline cache'
# shellcheck disable=SC2016 # BASELINE_LOG must expand when the generated fixture executes.
printf '%s\n' '#!/usr/bin/env sh' 'echo run >> "$BASELINE_LOG"' > "$TMP/fake-bin/make"
chmod +x "$TMP/fake-bin/make"
baseline_log="$TMP/baseline-runs"
PATH="$TMP/fake-bin:$PATH" BASELINE_LOG="$baseline_log" LOOMARR_REPO_ROOT="$TMP" \
	"$SCRIPT_DIR/agent.sh" baseline >/dev/null
PATH="$TMP/fake-bin:$PATH" BASELINE_LOG="$baseline_log" LOOMARR_REPO_ROOT="$TMP-wt" \
	"$SCRIPT_DIR/agent.sh" baseline >/dev/null
[ "$(wc -l < "$baseline_log" | tr -d ' ')" = 1 ]

# A gate that overlaps an edit cannot publish a green cache entry for the clean commit it started
# from. This catches agents beginning implementation while their required baseline is still running.
step 'baseline rejects concurrent edits'
git -C "$TMP" commit --allow-empty -qm 'new baseline key'
# shellcheck disable=SC2016 # LOOMARR_REPO_ROOT expands inside the generated fixture.
printf '%s\n' '#!/usr/bin/env sh' 'printf "changed during baseline\n" >> "$LOOMARR_REPO_ROOT/fixture"' > "$TMP/fake-bin/make"
chmod +x "$TMP/fake-bin/make"
if PATH="$TMP/fake-bin:$PATH" LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" baseline >/dev/null 2>&1; then
	echo 'agent-harness-test: baseline cached a worktree that changed during the gate' >&2
	exit 1
fi
git -C "$TMP" restore fixture

# Focused verification uses the shared classifier and the reverse-dependency closure rather than
# testing only the directory that happened to contain the edited file. Fake only the expensive
# command execution; the real classifiers still resolve Loomarr's actual package graph.
step 'dependency-aware focused verification'
git -C "$TMP" add -A
git -C "$TMP" commit -qm 'focused verification fixture'
mkdir -p "$TMP/internal/proposals/suggest"
printf 'package suggest\n' > "$TMP/internal/proposals/suggest/probe.go"
git -C "$TMP" add internal/proposals/suggest/probe.go
verify_log="$TMP-wt/verify-runs"
real_go="$(command -v go)"
verify_bin="$TMP-wt/verify-bin"
mkdir -p "$verify_bin"
# shellcheck disable=SC2016 # REAL_GO and VERIFY_LOG expand when the generated fixture executes.
printf '%s\n' '#!/usr/bin/env sh' 'if [ "$1" = test ]; then echo "go $*" >> "$VERIFY_LOG"; exit 0; fi' 'exec "$REAL_GO" "$@"' > "$verify_bin/go"
# shellcheck disable=SC2016 # VERIFY_LOG expands when the generated fixture executes.
printf '%s\n' '#!/usr/bin/env sh' 'echo "make $*" >> "$VERIFY_LOG"' > "$verify_bin/make"
chmod +x "$verify_bin/go" "$verify_bin/make"
staged_output="$(PATH="$verify_bin:$PATH" REAL_GO="$real_go" VERIFY_LOG="$verify_log" \
	BASE=HEAD LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" verify)"
printf '%s\n' "$staged_output" | grep -q 'internal/proposals/suggest/probe.go'
printf '%s\n' "$staged_output" | grep -q 'affected Go packages:'
git -C "$TMP" reset --hard -q HEAD
mkdir -p "$TMP/internal/proposals/suggest"
printf 'package suggest\n' > "$TMP/internal/proposals/suggest/probe.go"
: > "$verify_log"
verify_output="$(PATH="$verify_bin:$PATH" REAL_GO="$real_go" VERIFY_LOG="$verify_log" \
	BASE=HEAD LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" verify)"
printf '%s\n' "$verify_output" | grep -q 'CI impact gates: contracts,go,postgres,image'
printf '%s\n' "$verify_output" | grep -q 'local gates: go'
printf '%s\n' "$verify_output" | grep -q 'protected gates: contracts,postgres,image'
printf '%s\n' "$verify_output" | grep -q 'affected Go packages:'
printf '%s\n' "$verify_output" | grep -q 'completed local gates: go'
grep -q 'make -C .* fmt tags-verify' "$verify_log"
grep -q 'make -C .* lint PKG=.*internal/app.*internal/proposals/suggest' "$verify_log"
grep -q 'go test -race .*internal/app.*internal/proposals/suggest' "$verify_log"
worker_line="$(grep -n 'make -C .* rust-test-worker' "$verify_log" | head -1 | cut -d: -f1)"
eval_line="$(grep -n 'make -C .* eval-contract' "$verify_log" | head -1 | cut -d: -f1)"
lint_line="$(grep -n 'make -C .* lint PKG=' "$verify_log" | head -1 | cut -d: -f1)"
test_line="$(grep -n 'go test ' "$verify_log" | head -1 | cut -d: -f1)"
if [ -z "$worker_line" ] || [ -z "$eval_line" ] || [ -z "$lint_line" ] || [ -z "$test_line" ] || \
	[ "$worker_line" -ge "$eval_line" ] || [ "$eval_line" -ge "$lint_line" ] || [ "$lint_line" -ge "$test_line" ]; then
	echo 'agent-harness-test: scoped Go tests did not run universal prerequisites before lint and tests' >&2
	exit 1
fi

# A lint finding is part of the scoped verdict, not advisory output. Simulate the exact errcheck
# class that escaped #914's local verifier and require its non-zero status to reach the caller.
# shellcheck disable=SC2016 # VERIFY_LOG expands when the generated fixture executes.
printf '%s\n' '#!/usr/bin/env sh' 'echo "make $*" >> "$VERIFY_LOG"' \
	'case " $* " in *" lint "*) echo "probe.go:1: unchecked close (errcheck)" >&2; exit 1;; esac' > "$verify_bin/make"
if PATH="$verify_bin:$PATH" REAL_GO="$real_go" VERIFY_LOG="$verify_log" \
	BASE=HEAD LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" verify >/dev/null 2>"$TMP-wt/verify-failure"; then
	echo 'agent-harness-test: scoped verification ignored a lint failure' >&2
	exit 1
fi
grep -q 'errcheck' "$TMP-wt/verify-failure"
# shellcheck disable=SC2016 # VERIFY_LOG expands when the generated fixture executes.
printf '%s\n' '#!/usr/bin/env sh' 'echo "make $*" >> "$VERIFY_LOG"' > "$verify_bin/make"
chmod +x "$verify_bin/make"

# Evaluation-contract validation is an executable Go-scope prerequisite: a failure must reach the
# caller before linting or any Go test can make a focused verdict look green.
step 'evaluation contract precedes scoped Go verification'
: > "$verify_log"
# shellcheck disable=SC2016 # VERIFY_LOG expands when the generated fixture executes.
printf '%s\n' '#!/usr/bin/env sh' 'echo "make $*" >> "$VERIFY_LOG"' \
	'case " $* " in *" eval-contract "*) echo "evaluation contract failed" >&2; exit 1;; esac' > "$verify_bin/make"
if PATH="$verify_bin:$PATH" REAL_GO="$real_go" VERIFY_LOG="$verify_log" \
	BASE=HEAD LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" verify >/dev/null 2>"$TMP-wt/eval-contract-failure"; then
	echo 'agent-harness-test: scoped verification ignored an evaluation-contract failure' >&2
	exit 1
fi
grep -q 'evaluation contract failed' "$TMP-wt/eval-contract-failure"
grep -q 'make -C .* eval-contract' "$verify_log"
if grep -qE 'make -C .* lint PKG=|go test ' "$verify_log"; then
	echo 'agent-harness-test: scoped verification continued after an evaluation-contract failure' >&2
	exit 1
fi
# shellcheck disable=SC2016 # VERIFY_LOG expands when the generated fixture executes.
printf '%s\n' '#!/usr/bin/env sh' 'echo "make $*" >> "$VERIFY_LOG"' > "$verify_bin/make"
chmod +x "$verify_bin/make"
rm -rf "$TMP/internal"

# Cross-cutting Go inputs make go_full an observable local scope modifier. The local success line
# includes it only after the complete package set has run; Docker-backed Postgres and release-image
# certification remain named as protected evidence rather than being implied by that success.
step 'complete Go scope accounting'
mkdir -p "$TMP/internal/app"
printf 'package app\n' > "$TMP/internal/app/probe.go"
: > "$verify_log"
verify_output="$(PATH="$verify_bin:$PATH" REAL_GO="$real_go" VERIFY_LOG="$verify_log" \
	BASE=HEAD LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" verify)"
all_go_packages="$(cd "$project_root" && go list ./... | wc -l | tr -d ' ')"
printf '%s\n' "$verify_output" | grep -q 'CI impact gates: contracts,go,go_full,postgres,image'
printf '%s\n' "$verify_output" | grep -q 'local gates: go,go_full'
printf '%s\n' "$verify_output" | grep -q 'protected gates: contracts,postgres,image'
printf '%s\n' "$verify_output" | grep -q "affected Go packages: $all_go_packages (complete)"
printf '%s\n' "$verify_output" | grep -q 'completed local gates: go,go_full'
grep -q 'make -C .* lint PKG=\./cmd/' "$verify_log"
if grep 'make -C .* lint PKG=' "$verify_log" | grep -q 'github.com/loomarr/loomarr/'; then
	echo 'agent-harness-test: full-scope lint received module import paths instead of package patterns' >&2
	exit 1
fi
rm -rf "$TMP/internal"

# Shared-client verification is locally executable and must not disappear behind the native and
# browser gates that protected CI owns.
step 'client gate accounting'
mkdir -p "$TMP/web/apps/mobile"
printf 'export {}\n' > "$TMP/web/apps/mobile/probe.ts"
: > "$verify_log"
verify_output="$(PATH="$verify_bin:$PATH" REAL_GO="$real_go" VERIFY_LOG="$verify_log" \
	BASE=HEAD LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" verify)"
printf '%s\n' "$verify_output" | grep -q 'CI impact gates: clients,apple_mobile,expo_android_mobile'
printf '%s\n' "$verify_output" | grep -q 'local gates: clients'
printf '%s\n' "$verify_output" | grep -q 'protected gates: apple_mobile,expo_android_mobile'
printf '%s\n' "$verify_output" | grep -q 'completed local gates: clients'
grep -q 'make -C .* clients' "$verify_log"
if grep -q 'make -C .* eval-contract' "$verify_log"; then
	echo 'agent-harness-test: client verification ran the Go evaluation-contract prerequisite' >&2
	exit 1
fi
rm -rf "$TMP/web"

# Policy-only changes run policy validation without expanding into the complete repository audit.
step 'policy-focused verification'
mkdir -p "$TMP/.github/workflows"
printf 'name: fixture\n' > "$TMP/.github/workflows/ci.yml"
: > "$verify_log"
verify_output="$(PATH="$verify_bin:$PATH" REAL_GO="$real_go" VERIFY_LOG="$verify_log" \
	BASE=HEAD LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" verify)"
printf '%s\n' "$verify_output" | grep -q 'affected local evidence selected by CI impact'
printf '%s\n' "$verify_output" | grep -q 'CI impact gates: policy'
printf '%s\n' "$verify_output" | grep -q 'local gates: policy'
printf '%s\n' "$verify_output" | grep -q 'completed local gates: policy'
grep -q 'make -C .* ci-lint release-verify' "$verify_log"
if grep -qE 'make -C .* (eval-contract|verify .*SCOPE=all|check-static|test)($| )|agent.sh verify-all' "$verify_log"; then
	echo 'agent-harness-test: policy verification expanded into the complete audit' >&2
	exit 1
fi
rm -rf "$TMP/.github"

# Process ownership is the worktree cwd, not the globally shared process name.
step 'process ownership'
printf '%s\n' 'package main' 'import "time"' 'func main() { time.Sleep(30 * time.Second) }' > "$TMP/loomarr-dev.go"
go build -o "$TMP/loomarr-dev-fixture" "$TMP/loomarr-dev.go"
mkdir "$TMP-gone"
cp "$TMP/loomarr-dev-fixture" "$TMP-gone/loomarr-dev"
( cd "$TMP-gone" && exec ./loomarr-dev 30 ) & stale_pid=$!; pids="$pids $stale_pid"
sleep 0.05
rm -rf "$TMP-gone"
cp "$TMP/loomarr-dev-fixture" "$TMP/loomarr-dev"
cp "$TMP/loomarr-dev-fixture" "$TMP-wt/loomarr-dev"
( cd "$TMP" && exec ./loomarr-dev 30 ) & first_pid=$!; pids="$pids $first_pid"
( cd "$TMP-wt" && exec ./loomarr-dev 30 ) & second_pid=$!; pids="$pids $second_pid"
# shellcheck disable=SC1091 # SCRIPT_DIR is resolved at runtime.
. "$SCRIPT_DIR/dev-processes.sh"
wait_for_repo_pid "$first_pid" loomarr-dev "$TMP"
wait_for_repo_pid "$second_pid" loomarr-dev "$TMP-wt"

# Worktree creation is product-neutral and does not copy credentials by default.
step 'claimed worktree creation and dependency visibility'
printf 'SECRET=fixture\n' > "$TMP/.env"
BASE=HEAD WORKTREE_PATH="$TMP-third" AGENT_WORKTREE_SKIP_BOOTSTRAP=1 LOOMARR_REPO_ROOT="$TMP" \
	"$SCRIPT_DIR/agent.sh" worktree third third-task agent-contract >/dev/null
[ -d "$TMP-third" ]
[ ! -e "$TMP-third/.env" ]
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" status | grep 'third-task.*agent-contract' >/dev/null

BASE=third WORKTREE_PATH="$TMP-fourth" AGENT_WORKTREE_SKIP_BOOTSTRAP=1 LOOMARR_REPO_ROOT="$TMP" \
	"$SCRIPT_DIR/agent.sh" worktree fourth fourth-task '' third-task >/dev/null
LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" status | grep 'fourth-task.*third-task' >/dev/null

if AGENT_WORKTREE_LIMIT=3 BASE=HEAD WORKTREE_PATH="$TMP-fifth" AGENT_WORKTREE_SKIP_BOOTSTRAP=1 \
	LOOMARR_REPO_ROOT="$TMP" "$SCRIPT_DIR/agent.sh" worktree fifth fifth-task '' >/dev/null 2>&1; then
	echo 'agent-harness-test: worktree backlog limit was not enforced' >&2
	exit 1
fi
ALLOW_WORKTREE_BACKLOG=1 AGENT_WORKTREE_LIMIT=3 BASE=HEAD WORKTREE_PATH="$TMP-fifth" \
	AGENT_WORKTREE_SKIP_BOOTSTRAP=1 LOOMARR_REPO_ROOT="$TMP" \
	"$SCRIPT_DIR/agent.sh" worktree fifth fifth-task '' >/dev/null

"$SCRIPT_DIR/agent-worktree-gc-test.sh" >/dev/null

echo 'agent-harness-test: ok'
