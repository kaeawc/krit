#!/usr/bin/env bash
# Checks that krit_aspect's persistent worker, whose one krit-fir JVM serves
# every target (#1666), reports exactly what one JVM per action does.
#
# Usage: scripts/bazel-worker-parity.sh [extra bazel args...]
#
# Generates chained kt_jvm_library targets under bazel/e2e/parity_generated/
# (removed afterwards) whose files share names and declarations but not
# types, with FIR-only findings that depend on the previous target's jar,
# builds their Krit actions with --@krit//:worker=false and =true, and diffs
# every target's report. Then does the same for //custom_rules:iso_a and
# :iso_b with custom rules, so one custom-rule host serves both (#2258).
#
# Env: as scripts/bazel-worker-bench.sh (BAZEL, KRIT_BAZEL_LOCAL_DIST).
set -euo pipefail
repo_root="$(cd "$(dirname "$0")/.." && pwd)"
BAZEL="${BAZEL:-bazel}"
DIST="${KRIT_BAZEL_LOCAL_DIST:-${DIST:-${XDG_CACHE_HOME:-$HOME/.cache}/krit/bazel-e2e-dist}}"
if [ ! -x "$DIST/krit" ] || [ ! -f "$DIST/krit-fir.jar" ]; then
  echo "ERROR: $DIST has no krit and krit-fir.jar; run scripts/bazel-e2e-local.sh first" >&2
  exit 1
fi
export KRIT_BAZEL_LOCAL_DIST="$DIST"
e2e="$repo_root/bazel/e2e"
gen="$e2e/parity_generated"; out=$(mktemp -d)
trap 'rm -rf "$gen" "$out"' EXIT
rm -rf "$gen"
n=8
for i in $(seq 1 $n); do
  mkdir -p "$gen/t$i"
  dep=""
  if [ "$i" -gt 1 ]; then
    dep="    deps = [\"//parity_generated/t$((i - 1))\"],"
  fi
  printf 'load("@rules_kotlin//kotlin:jvm.bzl", "kt_jvm_library")\n\nkt_jvm_library(\n    name = "t%s",\n    srcs = glob(["*.kt"]),\n    visibility = ["//visibility:public"],\n%s\n)\n' "$i" "$dep" > "$gen/t$i/BUILD.bazel"
  # Same file and declaration names in every target, different types: a leaked session or
  # verdict would report the wrong finding set.
  ty="String?"
  if [ $((i % 2)) = 0 ]; then
    ty="String"
  fi
  cat > "$gen/t$i/Shared.kt" << KT
package parity.t$i

class Holder(val name: $ty)

fun len(h: Holder): Int? = h.name?.length
KT
  if [ "$i" -gt 1 ]; then
    printf 'package parity.t%s\n\nfun up(h: parity.t%s.Holder): Int? = h.name?.length\n' "$i" "$((i - 1))" > "$gen/t$i/Up.kt"
  fi
done
cd "$e2e"
# shellcheck disable=SC2086
build() {
  $BAZEL build --lockfile_mode=off --noshow_progress --symlink_prefix=/ --aspects=@krit//:defs.bzl%krit_aspect \
    --output_groups=krit ${extra[@]+"${extra[@]}"} "$@" > "$out/build.log" 2>&1 || {
    cat "$out/build.log"
    exit 1
  }
}
extra=("$@")
# ${extra[@]+...}: an empty array is unset to bash 3.2 under set -u.
# shellcheck disable=SC2086
bin="$($BAZEL info --lockfile_mode=off ${extra[@]+"${extra[@]}"} bazel-bin 2> /dev/null)"
# One worker instance, so one JVM serves every target of the worker run.
for mode in false true; do
  build --@krit//:worker=$mode --worker_max_instances=Krit=1 --execution_log_json_file="$out/$mode.json" //parity_generated/...
  mkdir -p "$out/$mode"
  for i in $(seq 1 $n); do cp "$bin/parity_generated/t$i/t$i.krit.txt" "$out/$mode/t$i.txt"; done
done
# The Krit actions of a build's execution log ($1), which must be $2 and all run on the persistent worker.
worker_runs() {
  python3 - "$1" "$2" << 'PY'
import json, sys
text = open(sys.argv[1]).read()
decoder, pos, runners = json.JSONDecoder(), 0, []
while pos < len(text):
    while pos < len(text) and text[pos].isspace():
        pos += 1
    if pos >= len(text):
        break
    entry, pos = decoder.raw_decode(text, pos)
    if entry.get("mnemonic") == "Krit" and not (entry.get("cacheHit") or entry.get("remoteCacheHit")):
        runners.append((entry.get("targetLabel", "?"), entry.get("runner", "")))
if len(runners) != int(sys.argv[2]) or any("worker" not in r for _, r in runners):
    sys.exit("ERROR: want %s Krit actions run on the persistent worker, got runners %s" % (sys.argv[2], runners))
PY
}
worker_runs "$out/true.json" "$n"
findings="$(cat "$out/true"/*.txt | grep -c UnnecessarySafeCall || true)"
# Targets 2, 4, 6, 8 (non-null names) and the Up.kt of 3, 5, 7 (a non-null
# dependency's type): a FIR-only finding each.
want=$((n / 2 + (n - 1) / 2))
if [ "$findings" != "$want" ]; then
  cat "$out/true"/*.txt >&2
  echo "ERROR: $findings UnnecessarySafeCall findings on the worker, want $want" >&2
  exit 1
fi
if diff -r "$out/false" "$out/true"; then
  echo "OK: $n targets on one worker JVM, the same reports as one JVM per action ($findings FIR-only findings)"
else
  echo "ERROR: the shared worker JVM changed results"
  exit 1
fi

# One custom-rule host for two targets (#2258). iso_a and iso_b have the same
# Caller.kt, but their deps define Probe.ping() as Int and as String, and
# e2e.PingType reports the type the resolver gives. A host that analyzed one
# target with the other's sources or classpath reports the other type, or
# "unresolved".
rules=(--@krit//:custom_rules=//custom_rules:rules)
# shellcheck disable=SC2086
rules_bin="$($BAZEL info --lockfile_mode=off ${extra[@]+"${extra[@]}"} "${rules[@]}" bazel-bin 2> /dev/null)"
for mode in false true; do
  build "${rules[@]}" --@krit//:worker=$mode --worker_max_instances=Krit=1 \
    --execution_log_json_file="$out/rules-$mode.json" //custom_rules:iso_a //custom_rules:iso_b
  mkdir -p "$out/rules-$mode"
  for t in iso_a iso_b; do cp "$rules_bin/custom_rules/$t.krit.txt" "$out/rules-$mode/$t.txt"; done
done
worker_runs "$out/rules-true.json" 2
for want in "iso_a custom_rules/iso/a/Caller.kt:5:1:.*e2e.PingType.* ping() returns kotlin.Int$" \
  "iso_b custom_rules/iso/b/Caller.kt:5:1:.*e2e.PingType.* ping() returns kotlin.String$"; do
  t="${want%% *}"
  report="$out/rules-true/$t.txt"
  if [ "$(grep -c e2e.PingType "$report")" != 1 ] || ! grep -q "${want#* }" "$report"; then
    cat "$report" >&2
    echo "ERROR: //custom_rules:$t's report on the worker lacks its own e2e.PingType finding, or has another" >&2
    exit 1
  fi
done
if diff -r "$out/rules-false" "$out/rules-true"; then
  echo "OK: //custom_rules:iso_a and :iso_b on one custom-rule host, each with its own classpath's e2e.PingType finding"
else
  echo "ERROR: the shared custom-rule host changed results"
  exit 1
fi
