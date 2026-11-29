#!/usr/bin/env bash
# Prints the -timeout for go test runs that must agree with `make test`:
# $KRIT_GO_TEST_TIMEOUT when set (to raise it for one run on a slow
# machine), else the Makefile's `GO_TEST_TIMEOUT := <duration>` line.
# `make test` applies the same override; scripts/pre-push.sh and
# scripts/integration-test.sh call this, so the three cannot drift
# (#1988, #1962).
set -euo pipefail
cd "$(dirname "$0")/.."
timeout=${KRIT_GO_TEST_TIMEOUT:-$(sed -n 's/^GO_TEST_TIMEOUT[[:space:]]*:*=[[:space:]]*\([0-9a-z.]*\)[[:space:]]*$/\1/p' Makefile | head -n 1)}
if ! [[ $timeout =~ ^([0-9]+(\.[0-9]+)?(ns|us|ms|s|m|h))+$ ]]; then
	echo "go-test-timeout: '$timeout' is not a Go duration. Set KRIT_GO_TEST_TIMEOUT like 45m, or keep the Makefile's 'GO_TEST_TIMEOUT := <duration>' line." >&2
	exit 1
fi
printf '%s\n' "$timeout"
