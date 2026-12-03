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

// TestMissingOnRenderProcessGoneWarmRunAfterSuperclassEdit edits only the file declaring a WebViewClient's project
// superclass, adding and removing its onRenderProcessGone override, and checks that the warm (cached) scan reports
// what an uncached scan does (#2121): the rule reads the superclass's members through the resolver, and the
// per-file cache re-analyzes a file when a declaration it resolves through changes (#1778).
func TestMissingOnRenderProcessGoneWarmRunAfterSuperclassEdit(t *testing.T) {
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
	write("build.gradle", "plugins {\n    id 'com.android.application'\n}\n\ndependencies {\n"+
		"    implementation 'androidx.webkit:webkit:1.18.0'\n}\n")
	write("src/main/kotlin/p/Client.kt", `package p

class Client : BaseClient()

class Plain : android.webkit.WebViewClient()

class Opaque : com.thirdparty.ClosedClient()
`)
	base := func(handler string) string {
		return "package p\n\nimport android.webkit.WebView\nimport android.webkit.WebViewClient\n\nopen class BaseClient : MidClient()\n\n" +
			"open class MidClient : WebViewClient() {\n" + handler + "}\n"
	}
	const handler = "    override fun onRenderProcessGone(view: WebView, detail: android.webkit.RenderProcessGoneDetail): Boolean = true\n"
	const wrongArity = "    fun onRenderProcessGone(view: WebView) {}\n"
	scan := func(extra ...string) string {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-type-oracle", "-f", "json", "-q"}, extra...)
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
			if f.Rule == "MissingOnRenderProcessGone" {
				keys = append(keys, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
			}
		}
		sort.Strings(keys)
		return strings.Join(keys, "\n")
	}
	const reported = "Base.kt:6\nBase.kt:8\nClient.kt:3\nClient.kt:5"
	const handled = "Client.kt:5"
	for _, step := range []struct{ name, base, want string }{
		{"no override anywhere", base(""), reported},
		{"override added", base(handler), handled},
		{"override removed", base(""), reported},
		{"one-parameter lookalike", base(wrongArity), reported},
		{"override restored", base(handler), handled},
	} {
		write("src/main/kotlin/p/Base.kt", step.base)
		warm := scan()
		uncached := scan("--no-cache")
		if uncached != step.want {
			t.Fatalf("%s: --no-cache findings:\n%s\nwant:\n%s", step.name, uncached, step.want)
		}
		if warm != uncached {
			t.Fatalf("%s: warm scan after only Base.kt changed differs from --no-cache:\nwarm:     %s\nno-cache: %s", step.name, warm, uncached)
		}
	}
}
