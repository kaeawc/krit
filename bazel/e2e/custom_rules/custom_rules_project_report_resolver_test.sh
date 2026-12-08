#!/usr/bin/env bash
# krit_project_report gives the project-scope resolver rule e2e.CrossPingType
# the classpath of //custom_rules:reach_use, so crossPing() resolves from
# //custom_rules:reach_api's header jar.
set -euo pipefail
plain=""
for f in "$@"; do
  case "$f" in
    *.krit.txt) plain="$f" ;;
  esac
done
cat "$plain"
grep -q "custom_rules/reach/use/Reacher.kt:5:.*e2e.CrossPingType.*crossPing() returns kotlin.Int" "$plain" || {
  echo "the project report did not resolve crossPing() against the target's classpath" >&2
  exit 1
}
