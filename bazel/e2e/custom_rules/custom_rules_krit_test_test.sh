#!/usr/bin/env bash
# A krit_test with custom_rules must fail on the custom rule's finding.
set -euo pipefail
if out=$("$1" 2>&1); then
  echo "$out"
  echo "krit_test passed on a file with a custom rule finding" >&2
  exit 1
fi
echo "$out"
case "$out" in
  *"custom_rules/app/App.kt:5:"*e2e.NoFixme*) ;;
  *) echo "krit_test failed without reporting the custom rule's finding" >&2; exit 1 ;;
esac
