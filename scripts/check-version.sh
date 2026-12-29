#!/usr/bin/env bash
# The release the pages install: helmfile.yaml takes the published chart, every pin is the version
# of Chart.yaml, and that one is not older than the newest release tag of origin.
# Release order: merge the version bump of Chart.yaml and the pins, then tag that commit. A tag
# before the merge turns lint red on every branch.
# Usage: scripts/check-version.sh
set -euo pipefail
cd "$(dirname "$0")/.."
fail=0
bad() { echo "version: $*" >&2; fail=1; }

version=$(sed -n 's/^version: //p' charts/any-agents-session-operator/Chart.yaml)
# Asked from origin: the checkout of CI has no tags. Release candidates are no release.
tags=$(git ls-remote --tags --refs origin 'v*')
released=$(sed -n 's|.*refs/tags/v\([0-9]*\.[0-9]*\.[0-9]*\)$|\1|p' <<<"$tags" | sort -V | tail -1)
[ "$(printf '%s\n' "$released" "$version" | sort -V | tail -1)" = "$version" ] ||
  bad "Chart.yaml has $version, the newest release is $released: set it and every pin to that"

grep -qxF '    chart: oci://ghcr.io/damnedmaker/charts/any-agents-session-operator' helmfile.yaml ||
  bad "helmfile.yaml does not install the published chart"
grep -qxF "    version: \"$version\"" helmfile.yaml || bad "helmfile.yaml does not pin $version"

# Image references everywhere, and the version install.md names in its text.
old=$({
  grep -rnoE 'any-agents-session-[a-z]+:[0-9]+\.[0-9]+\.[0-9]+' README.md docs examples helmfile.values.yaml
  grep -noE '`[0-9]+\.[0-9]+\.[0-9]+`' docs/install.md
} | grep -vE "[:\`]${version//./\\.}\`?\$" || true)
[ -z "$old" ] || bad "not $version:"$'\n'"$old"

[ "$fail" = 0 ] && echo "check-version ok" >&2
exit "$fail"
