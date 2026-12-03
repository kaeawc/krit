package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A WebView bridge class declared in another file decides JavascriptInterface (#1620). Editing only that file, to add
// and drop the @JavascriptInterface annotation, change its superclass, or swap the import the annotation resolves
// through, must change a warm run's findings exactly as a cache-free run's.
func TestJavascriptInterfaceWarmRunAfterBridgeClassEdit(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("app/build.gradle", "plugins {\n    id 'com.android.application'\n}\n\nandroid {\n    defaultConfig {\n        minSdk 21\n        targetSdk 34\n    }\n}\n")
	write("app/src/main/kotlin/p/Host.kt", `package p

import android.webkit.WebView

class Host(private val webView: WebView) {
    fun bind() {
        webView.addJavascriptInterface(KBridge(), "k")
        webView.addJavascriptInterface(JBridge(), "j")
        webView.addJavascriptInterface(ChildBridge(), "c")
    }
}
`)
	kotlin := func(annotation, imports string) string {
		return "package p\n\n" + imports + "\nopen class KBridge {\n    " + annotation + "fun go() {}\n}\n"
	}
	javaImporting := func(imports, annotation string) string {
		return "package p;\n\n" + imports + "\n\npublic class JBridge {\n    " + annotation + "public void go() {}\n}\n"
	}
	java := func(annotation string) string {
		return javaImporting("import android.webkit.JavascriptInterface;", annotation)
	}
	child := func(super string) string { return "package p\n\nclass ChildBridge : " + super + "\n" }
	scan := func(extra ...string) string {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-type-oracle", "--no-fir", "-f", "json", "-q"}, extra...)
		stdout, stderr, code := runKrit(t, append(args, dir)...)
		if code > 1 {
			t.Fatalf("krit exited %d: %s", code, stderr)
		}
		var report struct {
			Findings []scopeFinding `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		var keys []string
		for _, f := range report.Findings {
			if f.Rule == "JavascriptInterface" {
				keys = append(keys, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
			}
		}
		sort.Strings(keys)
		return strings.Join(keys, "\n")
	}
	const imp = "import android.webkit.JavascriptInterface\n"
	for _, step := range []struct {
		name, kt, j, child, want string
	}{
		{"nothing annotated", kotlin("", imp), java(""), child("KBridge()"), "Host.kt:7\nHost.kt:8\nHost.kt:9"},
		{"Kotlin bridge annotated", kotlin("@JavascriptInterface ", imp), java(""), child("KBridge()"), "Host.kt:8"},
		{"Java bridge annotated", kotlin("", imp), java("@JavascriptInterface\n    "), child("KBridge()"), "Host.kt:7\nHost.kt:9"},
		{"annotation through a star import", kotlin("@JavascriptInterface ", "import android.webkit.*\n"), java(""), child("KBridge()"), "Host.kt:8"},
		{"Java annotation through a star import", kotlin("", imp), javaImporting("import android.webkit.*;", "@JavascriptInterface\n    "), child("KBridge()"), "Host.kt:7\nHost.kt:9"},
		{"lookalike annotation", kotlin("@JavascriptInterface ", "import com.mycorp.JavascriptInterface\n"), java(""), child("KBridge()"), "Host.kt:7\nHost.kt:8\nHost.kt:9"},
		{"superclass is a library class", kotlin("", imp), java(""), child("com.thirdparty.Base()"), "Host.kt:7\nHost.kt:8"},
		{"annotation restored", kotlin("@JavascriptInterface ", imp), java(""), child("KBridge()"), "Host.kt:8"},
	} {
		write("app/src/main/kotlin/p/KBridge.kt", step.kt)
		write("app/src/main/java/p/JBridge.java", step.j)
		write("app/src/main/kotlin/p/ChildBridge.kt", step.child)
		warm, uncached := scan(), scan("--no-cache")
		if warm != uncached {
			t.Fatalf("%s: warm scan differs from --no-cache:\nwarm:     %q\nno-cache: %q", step.name, warm, uncached)
		}
		if uncached != step.want {
			t.Fatalf("%s: --no-cache findings %q, want %q", step.name, uncached, step.want)
		}
	}
}
