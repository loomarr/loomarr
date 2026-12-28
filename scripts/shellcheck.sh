#!/usr/bin/env sh
# Runs the one reviewed ShellCheck release with the given arguments, for `make shellcheck` and for
# actionlint in `make ci-lint`. A new release can bring new rules, so a copy on PATH would let a
# system update decide what the gate accepts (#5116).
#
# The first run downloads the official build into the gitignored .tools/shellcheck; one whose bytes
# do not match the digest here is refused.
set -eu

version=0.12.0
case "$(uname -s)-$(uname -m)" in
Linux-x86_64) build=linux.x86_64 digest=11b3672390576d2dc9d7172d52d51a90f917100b07e0f840a1a96bcc6bc9294e ;;
Linux-aarch64 | Linux-arm64) build=linux.aarch64 digest=67c620344c90f87fe229844d537bc45499c9e6bb93efeb136d0ccf05b6f51aed ;;
Darwin-arm64) build=darwin.aarch64 digest=c014f7e5f766d68c9ce6f2cd322f8c2b7e531dc7ad7f008b30ec76b6d606a307 ;;
Darwin-x86_64) build=darwin.x86_64 digest=5d7d970bb3b1f4bbc085bb832931732628969873df9e13678cd0204ab540fc65 ;;
*)
	echo "scripts/shellcheck.sh: no pinned ShellCheck for $(uname -s) $(uname -m)" >&2
	exit 1
	;;
esac

dir="$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)/.tools/shellcheck"
# The digest is in the name, so a changed pin never finds the build it replaces.
tool="$dir/$version-$digest"
if [ ! -x "$tool" ]; then
	mkdir -p "$dir"
	stage="$(mktemp -d "$dir/.stage.XXXXXX")"
	trap 'rm -rf "$stage"' EXIT
	trap 'exit 1' INT TERM
	curl --fail --location --silent --show-error --retry 3 --connect-timeout 20 --max-time 180 \
		--output "$stage/build.tar.gz" \
		"https://github.com/koalaman/shellcheck/releases/download/v$version/shellcheck-v$version.$build.tar.gz"
	if command -v sha256sum >/dev/null 2>&1; then
		printf '%s  %s\n' "$digest" "$stage/build.tar.gz" | sha256sum -c - >/dev/null
	else
		printf '%s  %s\n' "$digest" "$stage/build.tar.gz" | shasum -a 256 -c - >/dev/null
	fi
	tar -xzf "$stage/build.tar.gz" -C "$stage"
	# A rename, so two first runs side by side never see half a file.
	mv -f "$stage/shellcheck-v$version/shellcheck" "$tool"
	rm -rf "$stage"
	trap - EXIT INT TERM
fi
exec "$tool" "$@"
