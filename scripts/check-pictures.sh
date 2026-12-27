#!/usr/bin/env bash
# Fails when the image files under docs are not exactly the pictures of scripts/pictures.sh, or
# one of them is on no page.
set -euo pipefail
cd "$(dirname "$0")/.."
want=$(sed -n 's|^shot \([a-z-]*\) .*|docs/images/\1.svg|p' scripts/pictures.sh | sort)
have=$(find docs -type f | { grep -iE '\.(svg|png|jpe?g|gif|webp)$' || [ $? = 1 ]; } | sort)
diff <(echo "$want") <(echo "$have") >&2 ||
  { echo "check-pictures: docs has other images than scripts/pictures.sh writes (< missing, > extra)" >&2; exit 1; }
for f in $want; do
  grep -qF "](${f#docs/})" docs/*.md || grep -qF "]($f)" README.md ||
    { echo "check-pictures: $f is shown on no page" >&2; exit 1; }
done
