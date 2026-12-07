#!/usr/bin/env bash
# Gradle vs Bazel findings parity on playground/fir-coverage-android (#1677,
# #2140), the FIR coverage workflow's findings-parity check, run locally.
#
#   scripts/fir-coverage-parity.sh [OUT_DIR]
#       Run kritCheckAll (Gradle, loading :rules' custom rule jar) and
#       krit_aspect (Bazel, --@krit//:custom_rules=//rules) on the sample, with
#       the sample's krit.yml, then compare their findings. OUT_DIR (default
#       $TMPDIR/krit-fir-parity) gets both reports and findings-parity.check.json.
#   scripts/fir-coverage-parity.sh --compare GRADLE_SARIF BAZEL_SARIF_DIR [OUT_JSON]
#       Only compare: kritCheckAll's krit.sarif with every *.krit.sarif under
#       BAZEL_SARIF_DIR. The workflow's report job runs this.
#
# Exits 1 when a finding is reported by one build and not the other (and not
# in ci/findings-parity-allowlist.json), when a rule in the check's
# requiredRules has no finding on both sides, or when an allowlist entry is
# stale. The differences are printed.
#
# Needs krit and krit-fir.jar in playground/fir-coverage-android/.krit-bin/dist
# (go build -o <that dir>/krit ./cmd/krit; make fir-jar, then copy
# tools/krit-fir/build/libs/krit-fir.jar there), a JDK, ANDROID_HOME (SDK 36,
# build tools 36.0.0) and Bazelisk. BAZEL_STARTUP_ARGS (e.g.
# "--output_user_root=/tmp/x") goes before each bazel command.
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd)
sample="$repo/playground/fir-coverage-android"
ci="$sample/ci"

compare() {
  local gradle_sarif=$1 bazel_dir=$2 out=$3
  local bazel_sarifs=()
  while IFS= read -r f; do bazel_sarifs+=("$f"); done < <(find -L "$bazel_dir" -name '*.krit.sarif' -not -path '*.runfiles/*' | sort)
  if [ ${#bazel_sarifs[@]} -eq 0 ]; then
    echo "fir-coverage-parity: no *.krit.sarif under $bazel_dir" >&2
    return 1
  fi
  python3 "$ci/fir_coverage.py" parity "$out" \
    --thresholds "$ci/fir-coverage-thresholds.json" \
    --allowlist "$ci/findings-parity-allowlist.json" \
    --gradle "$gradle_sarif" --bazel "${bazel_sarifs[@]}"
  python3 -c 'import json, sys; sys.exit(0 if json.load(open(sys.argv[1]))["passed"] else 1)' "$out"
}

if [ "${1:-}" = "--compare" ]; then
  [ $# -ge 3 ] || { sed -n '2,20p' "$0" >&2; exit 2; }
  compare "$2" "$3" "${4:-$(dirname "$2")/findings-parity.check.json}"
  exit
fi

out=${1:-${TMPDIR:-/tmp}/krit-fir-parity}
mkdir -p "$out"
out=$(cd "$out" && pwd)
dist="$sample/.krit-bin/dist"
for f in "$dist/krit" "$dist/krit-fir.jar"; do
  [ -e "$f" ] || { echo "fir-coverage-parity: missing $f (see the header of $0)" >&2; exit 2; }
done
# shellcheck disable=SC2206 # word-split on purpose: several startup options.
bazel_startup=(${BAZEL_STARTUP_ARGS:-})

cd "$sample"
echo "== Gradle: kritCheckAll"
KRIT_FIR_JAR="$dist/krit-fir.jar" KRIT_NO_JAR_DOWNLOAD=1 \
  ./gradlew kritCheckAll --configuration-cache --no-build-cache --no-watch-fs \
  -PkritExportGenerated=false -PkritBinary="$dist/krit" > "$out/gradle-kritCheckAll.log" 2>&1 \
  || { tail -40 "$out/gradle-kritCheckAll.log" >&2; exit 1; }
cp build/reports/krit/all/krit.sarif "$out/gradle-kritCheckAll.sarif"

echo "== Bazel: krit_aspect with --@krit//:custom_rules=//rules"
# --keep_going and no exit on failure, as in the workflow: the known failed
# Krit actions (#1688) leave no report for their target.
# Remove reports from earlier runs: a failed //rules build leaves its dependents'
# old SARIF in bazel-bin, which would pass as current.
bazel_bin=$(bazel "${bazel_startup[@]}" info bazel-bin 2>/dev/null)
if [ -d "$bazel_bin" ]; then
  find -L "$bazel_bin" -name '*.krit.sarif' -not -path '*.runfiles/*' -exec rm -f {} + 2>/dev/null || true
fi
bazel "${bazel_startup[@]}" build --keep_going //... --aspects=@krit//:defs.bzl%krit_aspect --output_groups=krit \
  --@krit//:config=//:krit.yml --@krit//:custom_rules=//rules > "$out/bazel-krit-aspect.log" 2>&1 || true
rm -rf "$out/bazel-sarif"
mkdir -p "$out/bazel-sarif"
while IFS= read -r f; do
  mkdir -p "$out/bazel-sarif/$(dirname "$f")"
  cp "$bazel_bin/$f" "$out/bazel-sarif/$f"
done < <(cd "$bazel_bin" && find -L . -name '*.krit.sarif' -not -path '*.runfiles/*')

echo "== Compare"
compare "$out/gradle-kritCheckAll.sarif" "$out/bazel-sarif" "$out/findings-parity.check.json"
