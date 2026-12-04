#!/usr/bin/env bash
# krit_project_report runs the cross-file custom rule over the whole build,
# and not the file-scope one krit_aspect runs.
set -euo pipefail
plain=""
for f in "$@"; do
  case "$f" in
    *.krit.txt) plain="$f" ;;
  esac
done
cat "$plain"
grep -q "custom_rules/lib/Markers.kt:5:.*e2e.UnusedMarker.*LonelyMarker" "$plain" || {
  echo "the project report misses LonelyMarker's e2e.UnusedMarker finding" >&2
  exit 1
}
if grep -q "UsedMarker is not used" "$plain"; then
  echo "the project report calls UsedMarker unused although //custom_rules:app uses it" >&2
  exit 1
fi
if grep -q "e2e.NoFixme" "$plain"; then
  echo "the project report ran the file-scope custom rule" >&2
  exit 1
fi
