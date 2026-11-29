#!/bin/bash
# Regenerates internal/rules/lint_sam_tables_gen.go from the SDK's android.jar: its single-abstract-method interfaces
# and the removal methods Android Lint's ImplicitSamInstance check treats as removing an instance.
# usage: tools/lintdata/regen-sam-tables.sh [path/to/android.jar]
# Without an argument it uses the newest SDK platform under $ANDROID_HOME (or ~/Library/Android/sdk). The Lint
# classpath (for ASM) comes from lint-classpath.sh (set LINT_CLASSPATH_FILE to reuse a saved one).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
sdk="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
jar="${1:-$(ls -d "$sdk"/platforms/android-*/android.jar | sort -V | tail -1)}"
cp="$("$here/lint-classpath.sh")"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
javac -cp "$cp" -d "$work" "$here/GenSamTables.java"
# Write and format a scratch copy first, so a failing run leaves the checked-in table alone.
java -cp "$work:$cp" GenSamTables "$jar" > "$work/lint_sam_tables_gen.go"
gofmt -w "$work/lint_sam_tables_gen.go"
mv "$work/lint_sam_tables_gen.go" "$repo/internal/rules/lint_sam_tables_gen.go"
