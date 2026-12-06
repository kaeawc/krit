#!/usr/bin/env bash
# The project report runs module-aware rules over the Bazel target graph.
set -euo pipefail
plain="" sarif=""
for f in "$@"; do
  case "$f" in
    *.krit.txt) plain="$f" ;;
    *.krit.sarif) sarif="$f" ;;
  esac
done
cat "$plain"
grep -q "modules/a/Base.kt:.*ModuleDeadCode.*'ownOnly' in module //modules/a:base is used only within the module" "$plain" || {
  echo "the project report misses ownOnly's ModuleDeadCode finding: krit saw no target graph" >&2
  exit 1
}
for used in baseApi siblingOnly implApi; do
  if grep -q "'$used'" "$plain"; then
    echo "the project report calls $used dead or internal although another target uses it: the graph lost an edge" >&2
    exit 1
  fi
done
if grep -q "'extraOnly'" "$plain"; then
  echo "the project report calls extraOnly dead although Extra.kt calls it: Extra.kt was not scanned" >&2
  exit 1
fi
if grep -q "'extraUnused'" "$plain"; then
  echo "the project report checks Extra.kt, which no target lists and so belongs to no module" >&2
  exit 1
fi
# A Bazel target's module-level finding is at its BUILD file (#2232).
grep -q "^modules/a/BUILD.bazel:1:1:.*LayerDependencyViolation.*//modules/a:top .* must not depend on //modules/c:impl" "$plain" || {
  echo "the project report misses //modules/a:top's LayerDependencyViolation at modules/a/BUILD.bazel" >&2
  exit 1
}
if grep -q "build.gradle" "$plain"; then
  echo "the project report names a Gradle build file, which a Bazel build does not have" >&2
  exit 1
fi
if grep -q "ModuleDependencyCycle" "$plain"; then
  echo "ModuleDependencyCycle reported on a Bazel graph; it skips Bazel graphs (#1067)" >&2
  exit 1
fi
# The graph model is not a Gradle model: it must not add Gradle project
# attribution, which a report without it lacks.
if grep -Eq '"(byProject|project)"' "$sarif"; then
  echo "the SARIF report has Gradle project attribution from the module graph model" >&2
  exit 1
fi
