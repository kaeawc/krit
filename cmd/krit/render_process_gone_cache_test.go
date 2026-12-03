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

class Tagged : BaseClient(), com.thirdparty.Marker

class FromJava : JBase()
`)
	base := func(handler string) string {
		return "package p\n\nimport android.webkit.WebView\nimport android.webkit.WebViewClient\n\nopen class BaseClient : MidClient()\n\n" +
			"open class MidClient : WebViewClient() {\n" + handler + "}\n"
	}
	const handler = "    override fun onRenderProcessGone(view: WebView, detail: android.webkit.RenderProcessGoneDetail): Boolean = true\n"
	javaBase := func(handler string) string {
		return "package p;\n\nimport android.webkit.WebView;\nimport android.webkit.WebViewClient;\n\npublic class JBase extends WebViewClient {\n" +
			handler + "}\n"
	}
	const javaHandler = "    @Override\n    public boolean onRenderProcessGone(WebView view, android.webkit.RenderProcessGoneDetail detail) { return true; }\n"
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
	// Plain (5) is reported on its own; Opaque (7) extends a class krit cannot see and abstains; Tagged (9) has an
	// unseen interface beside its project superclass, which cannot hide the chain's missing handler.
	// FromJava (11) extends a Java class, whose methods the resolver does not record, so it abstains.
	const reported = "Base.kt:6\nBase.kt:8\nClient.kt:3\nClient.kt:5\nClient.kt:9"
	const handled = "Client.kt:5"
	for _, step := range []struct{ name, base, java, want string }{
		{"no override anywhere", base(""), javaBase(""), reported + "\nJBase.java:6"},
		{"override added", base(handler), javaBase(""), handled + "\nJBase.java:6"},
		{"override removed", base(""), javaBase(""), reported + "\nJBase.java:6"},
		{"one-parameter lookalike", base(wrongArity), javaBase(""), reported + "\nJBase.java:6"},
		{"Java override added", base(handler), javaBase(javaHandler), handled},
		{"override restored", base(handler), javaBase(""), handled + "\nJBase.java:6"},
	} {
		write("src/main/kotlin/p/Base.kt", step.base)
		write("src/main/java/p/JBase.java", step.java)
		warm := scan()
		uncached := scan("--no-cache")
		wantLines := strings.Split(step.want, "\n")
		sort.Strings(wantLines)
		if want := strings.Join(wantLines, "\n"); uncached != want {
			t.Fatalf("%s: --no-cache findings:\n%s\nwant:\n%s", step.name, uncached, want)
		}
		if warm != uncached {
			t.Fatalf("%s: warm scan after only Base.kt changed differs from --no-cache:\nwarm:     %s\nno-cache: %s", step.name, warm, uncached)
		}
	}
	// Deleting the superclass's file leaves Client.kt's chain unresolved, so it abstains.
	if err := os.Remove(filepath.Join(dir, "src/main/kotlin/p/Base.kt")); err != nil {
		t.Fatal(err)
	}
	warm, uncached := scan(), scan("--no-cache")
	if warm != uncached || strings.Contains(uncached, "Client.kt:3") {
		t.Fatalf("Base.kt deleted: warm %q, --no-cache %q; want equal and Client.kt:3 not reported", warm, uncached)
	}
}
