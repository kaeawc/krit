#!/usr/bin/env bash
# Folds every changelog.d/ fragment into CHANGELOG.md and deletes the fragments (#1807). See changelog.d/README.md.
#
#   scripts/changelog-assemble.sh                 # into ## [Unreleased]
#   scripts/changelog-assemble.sh X.Y.Z [DATE]    # release: rename ## [Unreleased] to ## [X.Y.Z] - DATE (default:
#                                                 # today, UTC) above a new empty ## [Unreleased], then fold into it
#   scripts/changelog-assemble.sh --force X.Y.Z   # fold into an ## [X.Y.Z] that already exists (a released section;
#                                                 # refused without --force, so a mistyped version fails)
#
# Every fragment is validated first; an invalid one changes nothing. With no fragments it changes nothing, so a
# second run is a no-op. Commit CHANGELOG.md and the deleted fragments together.
set -euo pipefail

usage() {
	echo "usage: scripts/changelog-assemble.sh [--force] [X.Y.Z [YYYY-MM-DD]]" >&2
	exit 2
}

cd "$(dirname "$0")/.."
args=(assemble)
if [ "${1:-}" = --force ]; then
	args+=(-force)
	shift
	[ $# -ge 1 ] || usage
fi
[ $# -le 2 ] || usage
if [ $# -ge 1 ]; then
	args+=(-version "$1")
fi
if [ $# -ge 2 ]; then
	args+=(-date "$2")
fi
exec go run ./internal/devtools/changelogfrag "${args[@]}"
