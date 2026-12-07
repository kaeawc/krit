#!/usr/bin/env bash
# A krit_test with custom_rules and no type_aware resolves ping() from
# //custom_rules:iso_int_api, a dependency of the target it checks.
set -euo pipefail
if out=$("$1" 2>&1); then
  echo "$out"
  echo "krit_test passed on a file with a custom rule finding" >&2
  exit 1
fi
echo "$out"
case "$out" in
  *"custom_rules/iso/a/Caller.kt:5:"*"ping() returns kotlin.Int"*) ;;
  *) echo "krit_test did not resolve ping() against the target's classpath" >&2; exit 1 ;;
esac
