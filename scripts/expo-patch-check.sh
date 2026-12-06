#!/usr/bin/env bash
# Report which pinned Expo-family packages have a newer patch in Expo's published set.
#
# The gate (`expo-doctor` in apps/mobile and apps/tv) runs offline and judges only whether the
# installed set agrees with the installed `expo` package's own bundledNativeModules.json. This
# script is the separate, non-blocking signal: it asks Expo's remote version map (`expo install
# --check`, online) which pins are behind, and prints them. It never installs, never runs `--fix`
# and never edits a manifest or web/pnpm-workspace.yaml, so pnpm's minimum release age still
# decides when a bump may land.
#
#   scripts/expo-patch-check.sh           print the report
#   scripts/expo-patch-check.sh --issue   also open, update or close the one tracking issue
#                                         (needs gh, GH_TOKEN and issues:write)
#
# Exit status is always 0. A check that could not run says so on stderr and leaves the issue
# untouched, so an Expo outage never closes an open report.
set -uo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
apps=(mobile tv)
title='Expo SDK patches are available'
label='expo-patch-available'
mode=${1:-}

collected=$(mktemp)
trap 'rm -f "$collected"' EXIT
printf '[]' >"$collected"

for app in "${apps[@]}"; do
	# `expo install --check` exits 1 when a package is behind and still prints the JSON report.
	out=$(cd "$root/web/apps/$app" && CI=1 pnpm exec expo install --check --json 2>/dev/null)
	if ! jq -e '.dependencies | type == "array"' <<<"$out" >/dev/null 2>&1; then
		echo "expo-patch-check: could not read Expo's version map for apps/$app; leaving the report as it is" >&2
		exit 0
	fi
	jq --arg app "$app" --argjson found "$(jq '.dependencies' <<<"$out")" \
		'. + ($found | map(. + {app: $app}))' "$collected" >"$collected.next" && mv "$collected.next" "$collected"
done

# One row per package and expected range, listing the apps that are behind.
rows=$(jq -r '
	group_by([.packageName, .expectedVersionOrRange])
	| map("| `\(.[0].packageName)` | \(map(.actualVersion) | unique | join(", ")) | \(.[0].expectedVersionOrRange) | \(map(.app) | unique | join(", ")) |")
	| .[]' "$collected")

if [ -z "$rows" ]; then
	echo "expo-patch-check: every pinned Expo package matches Expo's published set"
else
	echo "expo-patch-check: Expo publishes newer patches than our pins"
	printf '| package | pinned | Expo publishes | apps |\n|---|---|---|---|\n%s\n' "$rows"
fi

[ "$mode" = "--issue" ] || exit 0

# The label is the lookup key: the server filters on it, so the report stays findable however many
# other issues are open. A failed lookup must not read as "no issue", which would file a duplicate.
number=$(gh issue list --state open --label "$label" --json number --jq '.[0].number // empty') || {
	echo "expo-patch-check: could not list issues; leaving the report as it is" >&2
	exit 0
}

if [ -z "$rows" ]; then
	if [ -n "$number" ]; then
		gh issue close "$number" --comment "Every pinned Expo package matches Expo's published set again."
	fi
	exit 0
fi

body=$(printf '%s\n\n%s\n\n%s\n%s\n' \
	"Expo publishes newer patches than the pins in \`web/apps/mobile\` and \`web/apps/tv\`. This is a signal only: the Expo doctor gate checks the pins against the installed \`expo\` package, so nothing is failing." \
	"$(printf '| package | pinned | Expo publishes | apps |\n|---|---|---|---|\n%s' "$rows")" \
	"Bump the exact pins in a normal PR once pnpm's minimum release age allows the new versions. Do not run \`expo install --fix\` and do not add \`minimumReleaseAgeExclude\` entries: they bypass that supply-chain gate." \
	"_Updated by \`scripts/expo-patch-check.sh\` (weekly workflow \`expo-patches.yml\`); this issue closes itself when the pins catch up._")

if [ -n "$number" ]; then
	gh issue edit "$number" --body "$body"
else
	gh label create "$label" --color 0E8A16 --description "Expo publishes a patch newer than our pins" --force >/dev/null || {
		echo "expo-patch-check: could not ensure the $label label; leaving the report as it is" >&2
		exit 0
	}
	gh issue create --title "$title" --label "$label" --body "$body"
fi
exit 0
