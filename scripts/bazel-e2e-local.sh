#!/usr/bin/env bash
# End-to-end check of the krit Bazel module (bazel/) against the analyzer
# built from this checkout: krit from cmd/krit and the krit-fir jar from
# tools/krit-fir, handed to the module through KRIT_BAZEL_LOCAL_DIST instead
# of a release download. Runs `bazel test //...` in bazel/e2e twice with a
# disk cache, and `bazel clean` in between; the second run must be a full
# cache hit (every test "(cached)"), which checks that the krit actions and
# tests are deterministic and carry no machine-specific inputs, so a remote
# cache can share them. Then builds krit_aspect's output group over
# //typed/... the same way (every Krit action of the second build must be a
# cache hit), checks that per-target actions leave project-scope rules to
# krit_project_report, which gives module-aware rules the Bazel target
# graph (//modules:modules_report_test), and checks that
# --@krit//:fail_on_findings fails the build
# through a validation action on a target with findings, and only there,
# and that the rules_kotlin settings (kotlinc_opts, compiler plugins) reach
# krit-fir: without them //kotlin_settings's sources do not compile.
#
# Usage: scripts/bazel-e2e-local.sh [extra bazel test args...]
#
# Optional env:
#   KRIT_FIR_JAR  krit-fir jar to use (default: `make fir-jar`, which builds
#                 it once per source hash)
#   BAZEL         Bazel launcher (default bazel; bazelisk honours
#                 bazel/e2e/.bazelversion and USE_BAZEL_VERSION)
#   KRIT_E2E_ANDROID  set to 1 to also test bazel/e2e_android (rules_android
#                 targets; needs ANDROID_HOME with platform android-35 and
#                 build-tools 35.0.0)
#   DIST          directory for the local dist; Bazel's krit repositories
#                 link to its files, so it outlives the run (default:
#                 ~/.cache/krit/bazel-e2e-dist)

set -euo pipefail

repo_root="$(cd "$(dirname "$0")/.." && pwd)"
BAZEL="${BAZEL:-bazel}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
DIST="${DIST:-${XDG_CACHE_HOME:-$HOME/.cache}/krit/bazel-e2e-dist}"
mkdir -p "$DIST"
DIST="$(cd "$DIST" && pwd)"
disk_cache="$work/disk-cache"

cd "$repo_root"
# A shallow clone has no tags to describe; krit --version still needs to
# read as a version.
version="$(git describe --tags --always 2> /dev/null || true)"
case "$version" in
  *[0-9].[0-9]*) ;;
  *) version="0.0.0-dev+${version:-unknown}" ;;
esac
go build -ldflags "-s -w -X main.version=${version}" -o "$DIST/krit" ./cmd/krit/
jar="${KRIT_FIR_JAR:-}"
if [ -z "$jar" ]; then
  jar="$(bash scripts/build-dev-jar.sh krit-fir | tail -n 1)"
fi
if [ ! -f "$jar" ]; then
  echo "ERROR: krit-fir jar not found: $jar" >&2
  exit 1
fi
cp "$jar" "$DIST/krit-fir.jar"

cd "$repo_root/bazel/e2e"
export KRIT_BAZEL_LOCAL_DIST="$DIST"
run() {
  # BAZEL may carry startup options ("bazel --output_user_root=..."), so it
  # is split into words on purpose.
  # shellcheck disable=SC2086
  env -u KRIT_BAZEL_RELEASE -u KRIT_FIR_JAR $BAZEL test \
    --lockfile_mode=off \
    --test_output=errors \
    --noshow_progress \
    --symlink_prefix=/ \
    --disk_cache="$disk_cache" \
    "$@" //...
}

# The dist has no krit-lsp or krit-mcp, so the hub's aliases of them must not
# dangle: `bazel build @krit//:all` works, and naming a missing tool fails as
# incompatible. With the tools in the dist, they build.
echo "== @krit//:all with a local dist that lacks krit-lsp and krit-mcp"
# The dist outlives runs: drop servers an earlier run left in it.
rm -f "$DIST/krit-lsp" "$DIST/krit-mcp"
hub_build() {
  # shellcheck disable=SC2086
  env -u KRIT_BAZEL_RELEASE -u KRIT_FIR_JAR $BAZEL build \
    --lockfile_mode=off --noshow_progress --symlink_prefix=/ "$@"
}
missing_tool_fails() {
  if out="$(hub_build "$@" @krit//:krit-lsp 2>&1)"; then
    echo "ERROR: @krit//:krit-lsp built although the local dist has no krit-lsp" >&2
    exit 1
  fi
  if ! printf '%s\n' "$out" | grep -q 'incompatible'; then
    printf '%s\n' "$out" >&2
    echo "ERROR: building a missing local tool did not fail as incompatible" >&2
    exit 1
  fi
}
hub_build "$@" @krit//:all
missing_tool_fails "$@"

# Adding the tools to the same dist, then removing them, re-fetches the hub
# (the repository rules watch the paths they test).
cp "$DIST/krit" "$DIST/krit-lsp"
cp "$DIST/krit" "$DIST/krit-mcp"
hub_build "$@" @krit//:all @krit//:krit-lsp @krit//:krit-mcp
rm -f "$DIST/krit-lsp" "$DIST/krit-mcp"
hub_build "$@" @krit//:all
missing_tool_fails "$@"
echo "OK: local hub aliases follow the tools in the dist"

extra=("$@")
echo "== bazel test (first run)"
run "$@"

# shellcheck disable=SC2086
$BAZEL clean
echo "== bazel test (second run after bazel clean: every test must be cached)"
out="$(run "$@" 2>&1)" || {
  printf '%s\n' "$out"
  exit 1
}
printf '%s\n' "$out"
summary="$(printf '%s\n' "$out" | grep -E '^//[^ ]+ +.*(PASSED|FAILED|NO STATUS)' || true)"
if [ -z "$summary" ]; then
  echo "ERROR: no test summary in the second run" >&2
  exit 1
fi
if uncached="$(printf '%s\n' "$summary" | grep -v '(cached)')"; then
  echo "ERROR: the second run re-ran tests that should have been cache hits:" >&2
  printf '%s\n' "$uncached" >&2
  exit 1
fi
echo "OK: $(printf '%s\n' "$summary" | wc -l | tr -d ' ') tests, all cached on the second run"

build() {
  # shellcheck disable=SC2086
  env -u KRIT_BAZEL_RELEASE -u KRIT_FIR_JAR $BAZEL build \
    --lockfile_mode=off \
    --noshow_progress \
    --symlink_prefix=/ \
    --disk_cache="$disk_cache" \
    --aspects=@krit//:defs.bzl%krit_aspect \
    --output_groups=krit \
    "$@"
}

echo "== krit_aspect over //typed/... //kotlin_settings/... (first build)"
build ${extra[@]+"${extra[@]}"} //typed/... //kotlin_settings/...
# shellcheck disable=SC2086
$BAZEL clean
echo "== krit_aspect over //typed/... //kotlin_settings/... (second build after bazel clean: every Krit action must be a cache hit)"
log="$work/exec.json"
build ${extra[@]+"${extra[@]}"} --execution_log_json_file="$log" //typed/... //kotlin_settings/...
python3 - "$log" << 'PY'
import json, sys
text = open(sys.argv[1]).read()
decoder, pos, krit = json.JSONDecoder(), 0, []
while pos < len(text):
    while pos < len(text) and text[pos].isspace():
        pos += 1
    if pos >= len(text):
        break
    entry, pos = decoder.raw_decode(text, pos)
    if entry.get("mnemonic") == "Krit":
        krit.append(entry)
if not krit:
    sys.exit("ERROR: the execution log has no Krit actions")
missed = [e.get("targetLabel", "?") for e in krit if not (e.get("cacheHit") or e.get("remoteCacheHit"))]
if missed:
    sys.exit("ERROR: Krit actions re-ran instead of hitting the cache: " + ", ".join(missed))
print("OK: %d Krit actions, all cache hits after bazel clean" % len(krit))
PY

echo "== --@krit//:fail_on_findings fails the build on //typed/app's finding"
if out="$(build ${extra[@]+"${extra[@]}"} --@krit//:fail_on_findings //typed/app 2>&1)"; then
  printf '%s\n' "$out"
  echo "ERROR: the build passed although //typed/app has a krit finding" >&2
  exit 1
fi
case "$out" in
  *"krit reported findings in //typed/app:app"*UnnecessarySafeCall*) ;;
  *)
    printf '%s\n' "$out"
    echo "ERROR: the build failed without the krit validation's report" >&2
    exit 1
    ;;
esac
echo "== --@krit//:fail_on_findings passes on the clean //typed/lib"
build ${extra[@]+"${extra[@]}"} --@krit//:fail_on_findings //typed/lib

# Without the target's kotlinc_opts or compiler plugin the sources do not
# compile, so the Kotlin settings are what makes the FIR pass work.
for case in "settings_without_kotlinc_opts:'when' expression must be exhaustive" \
  "settings_without_plugin:'val' cannot be reassigned"; do
  target="//kotlin_settings:${case%%:*}"
  want="${case#*:}"
  echo "== $target: the Krit action fails without the Kotlin setting"
  if out="$(build ${extra[@]+"${extra[@]}"} "$target" 2>&1)"; then
    printf '%s\n' "$out"
    echo "ERROR: krit analyzed $target although it lacks the Kotlin setting it needs" >&2
    exit 1
  fi
  case "$out" in
    *"$want"*) ;;
    *)
      printf '%s\n' "$out"
      echo "ERROR: $target failed for another reason than: $want" >&2
      exit 1
      ;;
  esac
done
# A target whose srcs include a generated srcjar (#1688, #1632): its own
# file, in a Gradle-style src/main/kotlin, compiles against the srcjar's
# sources, so the action is not degraded and FIR reports the finding.
echo "== krit_aspect on //srcjar (a generated srcjar in srcs)"
build ${extra[@]+"${extra[@]}"} //srcjar/... > /dev/null 2>&1 || build ${extra[@]+"${extra[@]}"} //srcjar/...
# shellcheck disable=SC2086
grep -q "srcjar/src/main/kotlin/d/UsesGen.kt:5:.*UnnecessarySafeCall" \
  "$($BAZEL info ${extra[@]+"${extra[@]}"} bazel-bin 2> /dev/null)/srcjar/srcjar.krit.txt" || {
  # shellcheck disable=SC2086
  cat "$($BAZEL info ${extra[@]+"${extra[@]}"} bazel-bin 2> /dev/null)/srcjar/srcjar.krit.txt" >&2
  echo "ERROR: krit_aspect did not report //srcjar's FIR finding through the srcjar" >&2
  exit 1
}
# A minSdk set only by the build (#1682): with --@krit//:min_sdk_version=24
# the SDK_INT >= 21 check of //sdk is obsolete; without it the level is
# unknown and krit reports nothing.
echo "== --@krit//:min_sdk_version reaches krit_aspect's actions"
sdk_report() {
  build ${extra[@]+"${extra[@]}"} "$@" //sdk > /dev/null 2>&1 || {
    build ${extra[@]+"${extra[@]}"} "$@" //sdk
    return 1
  }
  # shellcheck disable=SC2086
  cat "$($BAZEL info ${extra[@]+"${extra[@]}"} bazel-bin 2> /dev/null)/sdk/sdk.krit.txt"
}
# Capture first: a failed build must fail the check, not pass it with no
# report (#2232).
sdk_default="$(sdk_report)" || {
  echo "ERROR: building //sdk's report without a minSdk failed" >&2
  exit 1
}
if printf '%s\n' "$sdk_default" | grep -q ObsoleteSdkInt; then
  echo "ERROR: //sdk reported ObsoleteSdkInt without a minSdk" >&2
  exit 1
fi
sdk_report --@krit//:min_sdk_version=24 | grep -q "sdk/Levels.kt:5:.*ObsoleteSdkInt.*always >= 24" || {
  sdk_report --@krit//:min_sdk_version=24 >&2
  echo "ERROR: --@krit//:min_sdk_version=24 did not reach //sdk's Krit action" >&2
  exit 1
}
echo "OK: krit_aspect"

# A remote cache shares a Krit action between machines only if its key
# names no machine-specific path: the command line, the params file, the
# environment and the model.json the action reads must all be relative to
# the execution root.
echo "== krit_aspect action keys carry no absolute paths"
# shellcheck disable=SC2086
env -u KRIT_BAZEL_RELEASE -u KRIT_FIR_JAR $BAZEL aquery \
  --lockfile_mode=off \
  --noshow_progress \
  --symlink_prefix=/ \
  --aspects=@krit//:defs.bzl%krit_aspect \
  --output_groups=krit \
  --include_param_files \
  --include_file_write_contents \
  --output=jsonproto \
  ${extra[@]+"${extra[@]}"} 'mnemonic("^(Krit|FileWrite)$", //typed/... + //kotlin_settings/...)' > "$work/aquery.json"
python3 - "$work/aquery.json" << 'PY'
import json, re, sys
graph = json.load(open(sys.argv[1]))
# An absolute path at the start of a value or after "=", ":", "," or a quote;
# "//pkg:name" labels are not paths.
absolute = re.compile(r'(?:^|[=:,"\s])/(?!/)')
krit, models, bad = 0, 0, []
for action in graph.get("actions", []):
    values = []
    if action.get("mnemonic") == "Krit":
        krit += 1
        values += action.get("arguments", [])
        values += [v.get("value", "") for v in action.get("environmentVariables", [])]
        for params in action.get("paramFiles", []):
            values += params.get("arguments", [])
    elif '"sourceSets"' in action.get("fileContents", ""):
        models += 1
        values.append(action["fileContents"])
    for value in values:
        for line in value.splitlines():
            if absolute.search(line):
                bad.append(line.strip())
if not krit or not models:
    sys.exit("ERROR: aquery found %d Krit actions and %d models" % (krit, models))
if bad:
    sys.exit("ERROR: Krit action keys name absolute paths:\n  " + "\n  ".join(sorted(set(bad))))
print("OK: %d Krit actions and %d models, no absolute paths" % (krit, models))
PY

# Compile avoidance: with rules_kotlin's ABI jars an implementation-only
# edit of //typed/lib leaves its compile jar, and so //typed/app's Krit
# action key, unchanged; only //typed/lib's own Krit action re-runs.
echo "== an implementation-only edit of //typed/lib re-runs only its own Krit action"
upstream="$repo_root/bazel/e2e/typed/lib/Upstream.kt"
cp "$upstream" "$work/Upstream.kt.orig"
trap 'cp "$work/Upstream.kt.orig" "$upstream"; rm -rf "$work"' EXIT
abi=(--define=experimental_use_abi_jars=1)
build ${extra[@]+"${extra[@]}"} "${abi[@]}" //typed/... > /dev/null 2>&1 || build ${extra[@]+"${extra[@]}"} "${abi[@]}" //typed/...
sed -i.bak 's/"upstream"/"upstream, edited"/' "$upstream" && rm -f "$upstream.bak"
build ${extra[@]+"${extra[@]}"} "${abi[@]}" --execution_log_json_file="$log" //typed/... > /dev/null 2>&1 ||
  build ${extra[@]+"${extra[@]}"} "${abi[@]}" //typed/...
cp "$work/Upstream.kt.orig" "$upstream"
trap 'rm -rf "$work"' EXIT
python3 - "$log" << 'PY'
import json, sys
text = open(sys.argv[1]).read()
decoder, pos, ran = json.JSONDecoder(), 0, []
while pos < len(text):
    while pos < len(text) and text[pos].isspace():
        pos += 1
    if pos >= len(text):
        break
    entry, pos = decoder.raw_decode(text, pos)
    if entry.get("mnemonic") == "Krit" and not (entry.get("cacheHit") or entry.get("remoteCacheHit")):
        ran.append(entry.get("targetLabel", "?"))
if not any(label.endswith("//typed/lib:lib") for label in ran):
    sys.exit("ERROR: //typed/lib's Krit action did not re-run after its source changed: %s" % ran)
if any(label.endswith("//typed/app:app") for label in ran):
    sys.exit("ERROR: an implementation-only edit of //typed/lib re-ran //typed/app's Krit action")
print("OK: compile avoidance (re-ran: %s)" % ", ".join(ran))
PY

# A target with `associates` (#1731): with ABI jars that strip internal
# declarations, //associates:lib's compile jar has no secretName, so krit
# must compile //associates:lib_test against lib's class jar, as a friend,
# like rules_kotlin does. The package's tests (the aspect report and the
# type-aware krit_test) must pass under that toolchain too.
echo "== //associates under ABI jars without internal declarations"
stripping=(--extra_toolchains=//associates:internal_stripping_toolchain)
# shellcheck disable=SC2086
env -u KRIT_BAZEL_RELEASE -u KRIT_FIR_JAR $BAZEL test \
  --lockfile_mode=off \
  --test_output=errors \
  --noshow_progress \
  --symlink_prefix=/ \
  --disk_cache="$disk_cache" \
  ${extra[@]+"${extra[@]}"} "${stripping[@]}" //associates/...
build ${extra[@]+"${extra[@]}"} "${stripping[@]}" //associates:lib_test > /dev/null 2>&1 || build ${extra[@]+"${extra[@]}"} "${stripping[@]}" //associates:lib_test
# shellcheck disable=SC2086
model="$($BAZEL info ${extra[@]+"${extra[@]}"} "${stripping[@]}" bazel-bin 2> /dev/null)/associates/lib_test.krit-model/model.json"
python3 - "$model" << 'PY'
import json, sys
source_set = json.load(open(sys.argv[1]))["projects"][0]["sourceSets"][0]
friends = source_set.get("friendPaths", [])
if len(friends) != 1 or not friends[0].endswith("associates/lib.jar"):
    sys.exit("ERROR: //associates:lib_test's model has no friend path to lib's class jar: %s" % friends)
if friends[0] not in source_set["classpath"]:
    sys.exit("ERROR: lib's class jar is not on //associates:lib_test's classpath")
abi = [jar for jar in source_set["classpath"] if "/associates/lib" in jar and jar.endswith(".abi.jar")]
if abi:
    sys.exit("ERROR: lib's ABI jar is still on //associates:lib_test's classpath: %s" % abi)
print("OK: //associates:lib_test compiles against lib's class jar as a friend")
PY

# Large targets' actions run in the krit_large exec group, and an
# execution platform's krit_large.<key> exec_properties reach them only.
# //:krit_large_test_platform adds krit-e2e-large=1 that way; the property
# is part of the cache key, so these actions execute (in the group, with
# the large resource estimate) instead of hitting the disk cache.
echo "== krit_large exec group: a platform's krit_large.* properties reach large Krit actions only"
large=(--extra_execution_platforms=//:krit_large_test_platform --@krit//:worker=false)
build ${extra[@]+"${extra[@]}"} "${large[@]}" --@krit//:large_target_sources=1 --execution_log_json_file="$log" //typed/lib > /dev/null 2>&1 ||
  build ${extra[@]+"${extra[@]}"} "${large[@]}" --@krit//:large_target_sources=1 //typed/lib
cp "$log" "$work/large.json"
build ${extra[@]+"${extra[@]}"} "${large[@]}" --execution_log_json_file="$log" //typed/app > /dev/null 2>&1 ||
  build ${extra[@]+"${extra[@]}"} "${large[@]}" //typed/app
python3 - "$work/large.json" "$log" << 'PY'
import json, sys
def krit_spawns(path):
    text = open(path).read()
    decoder, pos, out = json.JSONDecoder(), 0, []
    while pos < len(text):
        while pos < len(text) and text[pos].isspace():
            pos += 1
        if pos >= len(text):
            break
        entry, pos = decoder.raw_decode(text, pos)
        if entry.get("mnemonic") == "Krit":
            props = {p.get("name"): p.get("value") for p in entry.get("platform", {}).get("properties", [])}
            env = {e.get("name"): e.get("value") for e in entry.get("environmentVariables", [])}
            out.append((entry.get("targetLabel", "?"), bool(entry.get("cacheHit") or entry.get("remoteCacheHit")), props, env))
    return out
large, small = krit_spawns(sys.argv[1]), krit_spawns(sys.argv[2])
ran = [s for s in large if not s[1]]
if not ran:
    sys.exit("ERROR: no Krit action executed in the krit_large exec group: %s" % large)
if any(s[2].get("krit-e2e-large") != "1" for s in ran):
    sys.exit("ERROR: a large Krit action ran without the platform's krit_large property: %s" % ran)
if any(not s[3].get("JAVA_HOME") for s in ran):
    sys.exit("ERROR: a large Krit action has no JAVA_HOME: %s" % ran)
if not small or any("krit-e2e-large" in s[2] for s in small):
    sys.exit("ERROR: a Krit action below large_target_sources got the krit_large property: %s" % small)
print("OK: krit_large (%d large Krit actions ran with the property, %d other without)" % (len(ran), len(small)))
PY

# krit-fir runs on the tool JDK of the exec platform that runs the action
# (--tool_java_runtime_version), for both exec groups, never on the target
# JDK (--java_runtime_version): resolving the runtime toolchain type from the
# aspect would pick by the target platform and that flag (#1933). Actions
# that run on the wrong JDK also fail --fail-on-degraded or change JAVA_HOME,
# so this reads the JAVA_HOME of every Krit action. The two groups are not
# compared with each other: both resolve to the same execution platform here.
echo "== JAVA_HOME of large and small Krit actions follows --tool_java_runtime_version"
jdk=(--java_runtime_version=remotejdk_17 --tool_java_runtime_version=remotejdk_21)
build ${extra[@]+"${extra[@]}"} "${jdk[@]}" --@krit//:large_target_sources=1 --execution_log_json_file="$work/jdk-large.json" //typed/lib > /dev/null 2>&1 ||
  build ${extra[@]+"${extra[@]}"} "${jdk[@]}" --@krit//:large_target_sources=1 //typed/lib
build ${extra[@]+"${extra[@]}"} "${jdk[@]}" --execution_log_json_file="$work/jdk-small.json" //typed/app > /dev/null 2>&1 ||
  build ${extra[@]+"${extra[@]}"} "${jdk[@]}" //typed/app
python3 - "$work/jdk-large.json" "$work/jdk-small.json" << 'PY'
import json, sys
for path, group in zip(sys.argv[1:], ("krit_large", "default")):
    text = open(path).read()
    decoder, pos, homes = json.JSONDecoder(), 0, []
    while pos < len(text):
        while pos < len(text) and text[pos].isspace():
            pos += 1
        if pos >= len(text):
            break
        entry, pos = decoder.raw_decode(text, pos)
        if entry.get("mnemonic") == "Krit":
            env = {e.get("name"): e.get("value") for e in entry.get("environmentVariables", [])}
            homes.append(env.get("JAVA_HOME", ""))
    if not homes:
        sys.exit("ERROR: no Krit action in the %s exec group: %s" % (group, path))
    if any("remotejdk21" not in h or "remotejdk17" in h for h in homes):
        sys.exit("ERROR: a %s Krit action did not run on the tool JDK (remotejdk_21): %s" % (group, homes))
print("OK: Krit actions of both exec groups run on the tool JDK")
PY

# Project-scope rules: per target, krit_aspect runs only the file-scope
# rules (--@krit//:scope=file). With --@krit//:scope=all an action over
# //project/lib alone calls usedApi dead code although //project/app calls
# it; the default does not, and //project:project_report_test (above)
# checks the whole-build report has only unusedApi.
echo "== --@krit//:scope: per-target actions skip project-scope rules"
lib_report() {
  build ${extra[@]+"${extra[@]}"} --@krit//:config=//project:krit.yml "$@" //project/lib > /dev/null 2>&1 || {
    build ${extra[@]+"${extra[@]}"} --@krit//:config=//project:krit.yml "$@" //project/lib
    return 1
  }
  # shellcheck disable=SC2086
  cat "$($BAZEL info ${extra[@]+"${extra[@]}"} bazel-bin 2> /dev/null)/project/lib/lib.krit.txt"
}
lib_report --@krit//:scope=all | grep -q "DeadCode.*'usedApi'" || {
  echo "ERROR: --@krit//:scope=all did not run DeadCode per target" >&2
  exit 1
}
lib_default="$(lib_report)" || {
  echo "ERROR: building //project/lib's report with the default scope failed" >&2
  exit 1
}
if printf '%s\n' "$lib_default" | grep -q DeadCode; then
  echo "ERROR: the default per-target action ran the project-scope DeadCode rule" >&2
  exit 1
fi

# Module-aware rules per target (#2217): with --@krit//:scope=all each
# action gets the module graph of its target and the targets it compiles
# against. //modules/a:top reaches //modules/c:api only through
# //modules/c:facade's exports, and //modules/c:impl only through :api's,
# and scope_all.krit.yml forbids both edges. Neither facade has a compile
# jar, so only their export labels give the edge to :api (#2232). The
# findings are at modules/a/BUILD.bazel, not a Gradle build file.
# ModuleDeadCode needs a module's consumers, which one target's action does
# not see, so it stays in krit_project_report: //modules/a:base's
# siblingOnly, used by :top, would be reported here otherwise.
echo "== --@krit//:scope=all: per-target actions get their target's module graph"
modules_report() {
  local target="$1"
  shift
  build ${extra[@]+"${extra[@]}"} --@krit//:config=//modules:scope_all.krit.yml "$@" "//modules/a:$target" > /dev/null 2>&1 || {
    build ${extra[@]+"${extra[@]}"} --@krit//:config=//modules:scope_all.krit.yml "$@" "//modules/a:$target"
    return 1
  }
  # shellcheck disable=SC2086
  cat "$($BAZEL info ${extra[@]+"${extra[@]}"} bazel-bin 2> /dev/null)/modules/a/$target.krit.txt"
}
top_all="$(modules_report top --@krit//:scope=all)"
printf '%s\n' "$top_all" | grep -q "LayerDependencyViolation.*//modules/a:top .* must not depend on //modules/c:impl" || {
  printf '%s\n' "$top_all" >&2
  echo "ERROR: --@krit//:scope=all gave //modules/a:top's action no module graph with its export edges" >&2
  exit 1
}
printf '%s\n' "$top_all" | grep -q "LayerDependencyViolation.*//modules/a:top .* must not depend on //modules/c:api" || {
  printf '%s\n' "$top_all" >&2
  echo "ERROR: //modules/a:top's graph lost //modules/c:api, which it reaches through the exports-only //modules/c:facade" >&2
  exit 1
}
if printf '%s\n' "$top_all" | grep "LayerDependencyViolation" | grep -qv "^modules/a/BUILD.bazel:1:1:"; then
  printf '%s\n' "$top_all" >&2
  echo "ERROR: //modules/a:top's LayerDependencyViolation is not at modules/a/BUILD.bazel" >&2
  exit 1
fi
# The per-target and project graphs give //modules/a:top the same edges
# (#2232): the JVM targets of its deps and their exports, so
# //modules/c:generated, not :jar, the genrule that builds its jar.
build ${extra[@]+"${extra[@]}"} --@krit//:config=//modules:scope_all.krit.yml --@krit//:scope=all //modules/a:top //modules:modules_report > /dev/null 2>&1 || {
  build ${extra[@]+"${extra[@]}"} --@krit//:config=//modules:scope_all.krit.yml --@krit//:scope=all //modules/a:top //modules:modules_report
  exit 1
}
# shellcheck disable=SC2086
modules_bin="$($BAZEL info ${extra[@]+"${extra[@]}"} --@krit//:config=//modules:scope_all.krit.yml --@krit//:scope=all bazel-bin 2> /dev/null)/modules"
python3 - "$modules_bin/a/top.krit-graph/module-graph.json" "$modules_bin/modules_report.krit-project/module-graph.json" << 'PY'
import json, sys
def top(path):
    for project in json.load(open(path))["projects"]:
        if project["path"] == "//modules/a:top":
            return project
    sys.exit("ERROR: %s has no //modules/a:top" % path)
per_target, report = top(sys.argv[1]), top(sys.argv[2])
edges = per_target["sourceSets"][0]["projectDeps"]
if edges != report["sourceSets"][0]["projectDeps"]:
    sys.exit("ERROR: //modules/a:top's edges differ: per target %s, project report %s" % (edges, report["sourceSets"][0]["projectDeps"]))
want = ["//modules/a:base", "//modules/b:b", "//modules/c:api", "//modules/c:facade", "//modules/c:generated", "//modules/c:impl"]
if edges != want:
    sys.exit("ERROR: //modules/a:top's edges are %s, want %s" % (edges, want))
for project in (per_target, report):
    if project.get("buildFile") != "modules/a/BUILD.bazel":
        sys.exit("ERROR: //modules/a:top's buildFile is %r, want modules/a/BUILD.bazel" % project.get("buildFile"))
print("OK: //modules/a:top has the same edges in both graphs: %s" % ", ".join(edges))
PY
base_all="$(modules_report base --@krit//:scope=all)"
if printf '%s\n' "$base_all" | grep -q ModuleDeadCode; then
  printf '%s\n' "$base_all" >&2
  echo "ERROR: a per-target action ran ModuleDeadCode, which needs the target's consumers" >&2
  exit 1
fi
top_default="$(modules_report top)" || {
  echo "ERROR: building //modules/a:top's report with the default scope failed" >&2
  exit 1
}
if printf '%s\n' "$top_default" | grep -q LayerDependencyViolation; then
  printf '%s\n' "$top_default" >&2
  echo "ERROR: the default per-target action ran a module-aware rule" >&2
  exit 1
fi
# The default scope writes no graph and passes none, so its action keys stay
# as they were.
modules_aquery() {
  # shellcheck disable=SC2086
  env -u KRIT_BAZEL_RELEASE -u KRIT_FIR_JAR $BAZEL aquery --lockfile_mode=off --noshow_progress --symlink_prefix=/ \
    --aspects=@krit//:defs.bzl%krit_aspect --output_groups=krit --include_param_files \
    ${extra[@]+"${extra[@]}"} "$@" 'mnemonic("^Krit$", //modules/...)'
}
modules_aquery --@krit//:scope=all > "$work/aquery-all.txt"
modules_aquery > "$work/aquery-file.txt"
grep -q -- "--module-graph-model" "$work/aquery-all.txt" || {
  echo "ERROR: aquery shows no --module-graph-model in the --@krit//:scope=all actions" >&2
  exit 1
}
if ! grep -q "Mnemonic: Krit" "$work/aquery-file.txt" || grep -q "module-graph" "$work/aquery-file.txt"; then
  echo "ERROR: the default per-target actions are missing or read a module graph" >&2
  exit 1
fi
echo "OK: scope"

# Persistent worker: the Krit actions above ran on a multiplex worker that
# keeps one krit-fir JVM warm. It must still analyze each request from its
# own inputs only: fix //typed/app's finding, and the warm worker's report
# must lose it; restore it, and the report must have it again.
echo "== persistent worker: Krit actions run on the worker and see each edit"
consumer="$repo_root/bazel/e2e/typed/app/Consumer.kt"
cp "$consumer" "$work/Consumer.kt.orig"
restore_consumer() { cp "$work/Consumer.kt.orig" "$consumer"; }
trap 'restore_consumer; rm -rf "$work"' EXIT
report() {
  build ${extra[@]+"${extra[@]}"} --execution_log_json_file="$log" //typed/app > /dev/null 2>&1 || {
    build ${extra[@]+"${extra[@]}"} //typed/app
    return 1
  }
  # shellcheck disable=SC2086
  cat "$($BAZEL info ${extra[@]+"${extra[@]}"} bazel-bin 2> /dev/null)/typed/app/app.krit.txt"
}
sed -i.bak 's/upstream.name?.length/upstream.name.length/' "$consumer" && rm -f "$consumer.bak"
# Capture first: a failed build must fail here, not pass as "no finding".
edited="$(report)"
if printf '%s\n' "$edited" | grep -q UnnecessarySafeCall; then
  echo "ERROR: the worker reported a finding the edited source no longer has" >&2
  exit 1
fi
# The edited source is new to every cache, so this Krit action executed.
cp "$log" "$work/edited-exec.json"
restore_consumer
restored="$(report)"
printf '%s\n' "$restored" | grep -q "typed/app/Consumer.kt:5:57: .*UnnecessarySafeCall" || {
  echo "ERROR: the worker lost //typed/app's finding after the source was restored" >&2
  exit 1
}
trap 'rm -rf "$work"' EXIT
python3 - "$work/edited-exec.json" << 'PY'
import json, sys
text = open(sys.argv[1]).read()
decoder, pos, runners = json.JSONDecoder(), 0, []
while pos < len(text):
    while pos < len(text) and text[pos].isspace():
        pos += 1
    if pos >= len(text):
        break
    entry, pos = decoder.raw_decode(text, pos)
    if entry.get("mnemonic") == "Krit":
        runners.append(entry.get("runner", ""))
if not runners or any("worker" not in r for r in runners):
    sys.exit("ERROR: Krit actions did not run on the persistent worker: %s" % runners)
print("OK: persistent worker (%s)" % ", ".join(runners))
PY

# Custom rules on a persistent worker (#2140): every action a worker serves
# runs its custom rules in one custom-rule host, which loads the rule jar once
# and reloads it when its bytes change. A fresh server with one Krit worker
# builds several targets with the rules, then the same targets after an edit
# of a rule; the worker log names each host it starts.
echo "== persistent worker: one custom-rule JVM per worker, reloaded when the rule jar changes"
rule_src="$repo_root/bazel/e2e/custom_rules/rules/NoFixmeRule.kt"
cp "$rule_src" "$work/NoFixmeRule.kt.orig"
restore_rule() { cp "$work/NoFixmeRule.kt.orig" "$rule_src"; }
trap 'restore_rule; rm -rf "$work"' EXIT
rules=(--@krit//:custom_rules=//custom_rules:rules --worker_max_instances=Krit=1 --disk_cache=)
rules_targets=(//custom_rules:app //custom_rules:lib //typed/...)
# shellcheck disable=SC2086
$BAZEL shutdown
rules_build() {
  build ${extra[@]+"${extra[@]}"} "${rules[@]}" --execution_log_json_file="$1" "${rules_targets[@]}" > /dev/null 2>&1 || {
    build ${extra[@]+"${extra[@]}"} "${rules[@]}" "${rules_targets[@]}"
    exit 1
  }
}
rules_report() {
  # shellcheck disable=SC2086
  cat "$($BAZEL info ${extra[@]+"${extra[@]}"} "${rules[@]}" bazel-bin 2> /dev/null)/custom_rules/app.krit.txt"
}
rules_build "$work/rules-1.json"
first_rule="$(rules_report)"
if ! printf '%s\n' "$first_rule" | grep -q "FIXME left in source" || printf '%s\n' "$first_rule" | grep -q "edited rule"; then
  printf '%s\n' "$first_rule" >&2
  echo "ERROR: the worker did not run e2e.NoFixme on //custom_rules:app" >&2
  exit 1
fi
# shellcheck disable=SC2086
worker_logs="$($BAZEL info ${extra[@]+"${extra[@]}"} "${rules[@]}" output_base 2> /dev/null)/bazel-workers"
# Where each worker log ends after the first build, so the second build's lines can be told apart.
python3 - "$worker_logs" > "$work/rules-1-log-sizes.json" << 'PY'
import glob, json, os, sys
print(json.dumps({log: os.path.getsize(log) for log in glob.glob(os.path.join(sys.argv[1], "*Krit*.log"))}))
PY
sed -i.bak 's/"FIXME left in source"/"FIXME left in source, edited rule"/' "$rule_src" && rm -f "$rule_src.bak"
rules_build "$work/rules-2.json"
edited_rule="$(rules_report)"
restore_rule
printf '%s\n' "$edited_rule" | grep -q "FIXME left in source, edited rule" || {
  printf '%s\n' "$edited_rule" >&2
  echo "ERROR: the worker ran the old rule after the rule jar changed" >&2
  exit 1
}
python3 - "$work/rules-1.json" "$work/rules-2.json" "$worker_logs" "$work/rules-1-log-sizes.json" << 'PY'
import glob, json, os, re, sys
def krit_spawns(path):
    text = open(path).read()
    decoder, pos, out = json.JSONDecoder(), 0, []
    while pos < len(text):
        while pos < len(text) and text[pos].isspace():
            pos += 1
        if pos >= len(text):
            break
        entry, pos = decoder.raw_decode(text, pos)
        if entry.get("mnemonic") == "Krit" and not (entry.get("cacheHit") or entry.get("remoteCacheHit")):
            out.append((entry.get("targetLabel", "?"), entry.get("runner", "")))
    return out
first, second = krit_spawns(sys.argv[1]), krit_spawns(sys.argv[2])
if len(first) < 3:
    sys.exit("ERROR: want at least 3 Krit actions with custom rules in the first build, got %s" % first)
if not second:
    sys.exit("ERROR: no Krit action re-ran after the rule jar changed")
if any("worker" not in runner for _, runner in first + second):
    sys.exit("ERROR: Krit actions did not run on the persistent worker: %s" % (first + second))
# One worker serves both builds (--worker_max_instances=Krit=1), so exactly one host start in all of its logs: a
# worker Bazel replaced between the builds would start a second host, which would load the edited jar fresh.
sizes = json.load(open(sys.argv[4]))
starts = []
for log in sorted(glob.glob(os.path.join(sys.argv[3], "*Krit*.log"))):
    text = open(log, "rb").read().decode(errors="replace")
    for m in re.finditer(r"started custom-rule host, krit-fir PID (\d+)", text):
        starts.append((log, m.start(), m.group(1)))
if len(starts) != 1:
    sys.exit("ERROR: want exactly one custom-rule host start across the Krit worker logs, got %s" % starts)
log, offset, pid = starts[0]
if offset >= sizes.get(log, 0):
    sys.exit("ERROR: the custom-rule host started in the second build, not the first: %s" % log)
second_part = open(log, "rb").read()[sizes[log]:].decode(errors="replace")
if "kept custom-rule host, krit-fir PID %s\n" % pid not in second_part:
    sys.exit("ERROR: the edited build's requests did not run on the first build's custom-rule host (PID %s)" % pid)
print("OK: %d + %d Krit actions with custom rules, one custom-rule JVM (PID %s) for both builds" % (
    len(first), len(second), pid))
PY
trap 'rm -rf "$work"' EXIT

# One worker JVM serves every target (#1666): its reports must match one
# JVM per action on targets that share file and declaration names.
echo "== persistent worker: one JVM for every target, the same reports as one-shot"
BAZEL="$BAZEL" bash "$repo_root/scripts/bazel-worker-parity.sh" ${extra[@]+${extra[@]+"${extra[@]}"}}

# export_model: a krit model of the Bazel graph for scans outside Bazel. A
# plain krit run in the workspace then finds .krit/bazel-model and gets the
# targets' classpath and Kotlin settings: the FIR-only findings of //typed/app
# (a type from //typed/lib's jar) and //kotlin_settings (kotlinc_opts and the
# assignment plugin) need both.
echo "== bazel run @krit//:export_model, then krit outside Bazel"
# shellcheck disable=SC2086
BAZEL="$BAZEL" $BAZEL run --lockfile_mode=off --noshow_progress --symlink_prefix=/ \
  --disk_cache="$disk_cache" ${extra[@]+"${extra[@]}"} @krit//:export_model -- \
  --lockfile_mode=off --symlink_prefix=/ --disk_cache="$disk_cache" ${extra[@]+"${extra[@]}"} \
  //typed/... //kotlin_settings/...
models=(.krit/bazel-model/*.krit-model.json)
[ -f "${models[0]}" ] || {
  echo "ERROR: export_model wrote no .krit/bazel-model/*.krit-model.json" >&2
  exit 1
}
if grep -l '@@WORKSPACE@@\|@@EXECROOT@@' "${models[@]}"; then
  echo "ERROR: export_model left path placeholders in the models above" >&2
  exit 1
fi
scan_home="$work/scan-home"
mkdir -p "$scan_home"
# :settings shares kotlin_settings/ with :annotation. The model lists each
# target's own files, so a settings-group session applies :settings's
# kotlinc_opts to Settings.kt: it is authoritative (--min-fir-coverage 1 exits
# 2 when FIR gated a file) and its line-32 finding is FIR's, with no
# fir.requireAuthoritativeRules opt-out (#1775).
rc=0
scan="$(env -u KRIT_BAZEL_LOCAL_DIST HOME="$scan_home" KRIT_FIR_JAR="$DIST/krit-fir.jar" \
  KRIT_NO_JAR_DOWNLOAD=1 KRIT_NO_DAEMON_AUTOSTART=1 \
  "$DIST/krit" --no-daemon --no-cache --no-fir-daemon --fail-on-degraded --min-fir-coverage 1 -f plain --base-path . \
  typed/app/Consumer.kt kotlin_settings/Settings.kt 2>&1)" || rc=$?
printf '%s\n' "$scan"
if [ "$rc" != 1 ]; then
  echo "ERROR: krit exited $rc; want 1 (findings)" >&2
  exit 1
fi
for want in "typed/app/Consumer.kt:5:57:" "kotlin_settings/Settings.kt:32:"; do
  case "$scan" in
    *"$want"*UnnecessarySafeCall*) ;;
    *)
      echo "ERROR: krit with the exported model did not report UnnecessarySafeCall at $want" >&2
      exit 1
      ;;
  esac
done
rm -rf .krit/bazel-model
echo "OK: export_model"

if [ "${KRIT_E2E_ANDROID:-}" = 1 ]; then
  if [ -z "${ANDROID_HOME:-}" ]; then
    echo "ERROR: KRIT_E2E_ANDROID=1 needs ANDROID_HOME" >&2
    exit 1
  fi
  cd "$repo_root/bazel/e2e_android"
  echo "== bazel/e2e_android: bazel test (first run)"
  run ${extra[@]+"${extra[@]}"}
  # shellcheck disable=SC2086
  $BAZEL clean
  echo "== bazel/e2e_android: bazel test (second run after bazel clean: every test must be cached)"
  out="$(run ${extra[@]+"${extra[@]}"} 2>&1)" || {
    printf '%s\n' "$out"
    exit 1
  }
  printf '%s\n' "$out"
  if printf '%s\n' "$out" | grep -E '^//[^ ]+ +.*(PASSED|FAILED|NO STATUS)' | grep -v '(cached)'; then
    echo "ERROR: bazel/e2e_android re-ran tests that should have been cache hits" >&2
    exit 1
  fi
  echo "OK: bazel/e2e_android"
fi
