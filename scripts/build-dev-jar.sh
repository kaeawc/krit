#!/usr/bin/env bash
# Builds the krit-fir dev jar once per source hash (internal/devjar) under
# ${KRIT_DEV_JAR_DIR:-~/.krit/jars/dev}/<hash>/ and prints its path; a cached
# jar runs no Gradle.
#
#   KRIT_DEV_JAR_ROOT         repository to build (default: this script's)
#   KRIT_DEV_JAR_GRADLE_ARGS  extra gradlew arguments, e.g. --no-daemon
set -euo pipefail

tool="${1:-}"
case "$tool" in
  krit-fir) ;;
  *) echo "usage: scripts/build-dev-jar.sh krit-fir" >&2; exit 2 ;;
esac

repo_root="$(cd "${KRIT_DEV_JAR_ROOT:-$(dirname "$0")/..}" && pwd)"
cd "$repo_root"
source_hash="$(go run ./cmd/krit-dev-jar-hash "$tool")"
target_dir="${KRIT_DEV_JAR_DIR:-$HOME/.krit/jars/dev}/$source_hash"
target="$target_dir/$tool.jar"
if [[ -f "$target" ]]; then
  touch "$target_dir"
  echo "$target"
  exit 0
fi

# shellcheck disable=SC2086 # a list of gradlew arguments: split on purpose
(cd "tools/$tool" && ./gradlew ${KRIT_DEV_JAR_GRADLE_ARGS:-} shadowJar)
mkdir -p "$target_dir"
# BSD mktemp only substitutes trailing X placeholders.
temp_jar="$(mktemp "$target_dir/.$tool.jar.XXXXXXXX")"
trap 'rm -f "$temp_jar"' EXIT
cp "tools/$tool/build/libs/$tool.jar" "$temp_jar"
mv "$temp_jar" "$target"
echo "$target"
