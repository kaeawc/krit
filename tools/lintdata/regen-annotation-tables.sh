#!/bin/bash
# Regenerates internal/rules/lint_annotation_tables_gen.go: the @RequiresFeature APIs of androidx.webkit, the
# @RequiresWindowSdkExtension APIs of androidx.window, the @HalfFloat members of android.util.Half and the SDK's
# PackageManager FEATURE_ names.
# usage: tools/lintdata/regen-annotation-tables.sh
# WEBKIT_VERSION and WINDOW_VERSION pick the artifacts (defaults below). The SDK annotations come from the newest
# platform under $ANDROID_HOME (or ~/Library/Android/sdk). The Lint classpath (for ASM) comes from lint-classpath.sh.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
webkit="${WEBKIT_VERSION:-1.18.0}"
window="${WINDOW_VERSION:-1.5.1}"
sdk="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
platform="$(ls -d "$sdk"/platforms/android-* | sort -V | tail -1)"
cp="$("$here/lint-classpath.sh")"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
maven=https://dl.google.com/android/maven2
curl -fsSL -o "$work/webkit.aar" "$maven/androidx/webkit/webkit/$webkit/webkit-$webkit.aar"
curl -fsSL -o "$work/window.aar" "$maven/androidx/window/window/$window/window-$window.aar"
mkdir "$work/webkit" "$work/webkit-ann" "$work/window" "$work/sdk-ann"
(cd "$work/webkit" && jar xf ../webkit.aar classes.jar annotations.zip)
(cd "$work/webkit-ann" && jar xf ../webkit/annotations.zip)
(cd "$work/window" && jar xf ../window.aar classes.jar)
(cd "$work/sdk-ann" && jar xf "$platform/data/annotations.zip" android/util/annotations.xml)
javac -cp "$cp" -d "$work" "$here/GenAnnotationTables.java"
java -cp "$work:$cp" GenAnnotationTables "$work/webkit-ann/androidx/webkit/annotations.xml" "$work/webkit/classes.jar" \
	"$work/window/classes.jar" "$work/sdk-ann/android/util/annotations.xml" "$platform/android.jar" \
	> "$repo/internal/rules/lint_annotation_tables_gen.go"
gofmt -w "$repo/internal/rules/lint_annotation_tables_gen.go"
