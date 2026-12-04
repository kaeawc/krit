#!/usr/bin/env bash
# krit_project_report(custom_rules = []) loads no custom rules, even with
# --@krit//:custom_rules set.
set -euo pipefail
plain=""
for f in "$@"; do
  case "$f" in
    *.krit.txt) plain="$f" ;;
  esac
done
cat "$plain"
if grep -q "e2e\." "$plain"; then
  echo "the report with custom_rules = [] ran custom rules from --@krit//:custom_rules" >&2
  exit 1
fi
