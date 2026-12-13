package playsdkindexcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kaeawc/krit/internal/playsdkindex"
	"github.com/kaeawc/krit/internal/playsdkindex/snapshottest"
)

func snapshot() []byte {
	return snapshottest.EncodeGzip(snapshottest.Sdk{
		Name: "Example Ads",
		Libraries: []snapshottest.Library{{
			Group: "com.example", Artifact: "ads",
			Versions: []snapshottest.Version{
				{Version: "1.0.0", Severity: 1, Policies: []int{4}},
				{Version: "2.0.0", Latest: true},
			},
		}},
	})
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func project(t *testing.T) string {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"gradle/libs.versions.toml":  "[libraries]\nads = \"com.example:ads:1.0.0\"\nads-new = \"com.example:ads:2.0.0\"\n",
		"app/build.gradle.kts":       "dependencies {\n    implementation(\"com.example:ads:1.0.0\")\n}\n",
		"settings.gradle.kts":        "// implementation(\"com.example:ads:1.0.0\")\n",
		"app/build/tmp/build.gradle": "dependencies { implementation 'com.example:ads:1.0.0' }\n",
	})
	return root
}

func runCmd(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(context.Background(), args, &out, &errb)
	return out.String(), errb.String(), code
}

func TestCheckWithVendoredSnapshotMakesNoNetworkCall(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	snap := filepath.Join(t.TempDir(), "snapshot.gz")
	if err := os.WriteFile(snap, snapshot(), 0o644); err != nil {
		t.Fatal(err)
	}
	root := project(t)
	out, stderr, code := runCmd(t, "check", "--snapshot", snap, "--url", srv.URL, "--cache-dir", t.TempDir(), root)
	if code != 1 {
		t.Fatalf("exit %d, want 1; stderr:\n%s", code, stderr)
	}
	want := "app/build.gradle.kts:2: com.example:ads:1.0.0 violates Play policy (SDK_POLICY_USER_DATA); Play Console blocks releases with it\n" +
		"gradle/libs.versions.toml:2: com.example:ads:1.0.0 violates Play policy (SDK_POLICY_USER_DATA); Play Console blocks releases with it\n"
	if out != want {
		t.Fatalf("stdout:\n%s\nwant:\n%s", out, want)
	}
	if hits.Load() != 0 {
		t.Fatalf("vendored check made %d requests", hits.Load())
	}
}

func TestCheckOfflineWithoutCacheFails(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	_, stderr, code := runCmd(t, "check", "--offline", "--url", srv.URL, "--cache-dir", t.TempDir(), project(t))
	if code != 2 || !strings.Contains(stderr, "no cached Play SDK Index snapshot") {
		t.Fatalf("exit %d; stderr:\n%s", code, stderr)
	}
	if hits.Load() != 0 {
		t.Fatalf("offline check made %d requests", hits.Load())
	}
}

func TestFetchThenOfflineCheckReportsStaleness(t *testing.T) {
	body := snapshot()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	defer srv.Close()
	cache := t.TempDir()
	out, stderr, code := runCmd(t, "fetch", "--url", srv.URL, "--cache-dir", cache)
	if code != 0 || !strings.Contains(out, "fetched 1 libraries") {
		t.Fatalf("fetch exit %d; stdout %q stderr %q", code, out, stderr)
	}
	srv.Close()

	out, stderr, code = runCmd(t, "check", "--offline", "--json", "--cache-dir", cache, project(t))
	if code != 1 {
		t.Fatalf("check exit %d; stderr:\n%s", code, stderr)
	}
	var res checkJSON
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if res.Snapshot.Source != playsdkindex.SourceCache || res.Snapshot.Stale || len(res.Matches) != 2 {
		t.Fatalf("fresh offline check = %+v", res)
	}

	// A TTL shorter than the cache's age makes it stale; offline still uses
	// it and says so.
	_, stderr, code = runCmd(t, "check", "--offline", "--ttl", "1ns", "--cache-dir", cache, project(t))
	if code != 1 || !strings.Contains(stderr, "stale") {
		t.Fatalf("stale offline check exit %d; stderr:\n%s", code, stderr)
	}
	out, _, code = runCmd(t, "status", "--ttl", "1ns", "--cache-dir", cache)
	if code != 0 || !strings.Contains(out, "stale") || !strings.Contains(out, "libraries: 1") {
		t.Fatalf("status exit %d; stdout:\n%s", code, out)
	}
}

func TestCheckCleanProjectExitsZero(t *testing.T) {
	snap := filepath.Join(t.TempDir(), "snapshot.gz")
	if err := os.WriteFile(snap, snapshot(), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"build.gradle": "dependencies { implementation 'com.example:ads:2.0.0' }\n"})
	out, stderr, code := runCmd(t, "check", "--snapshot", snap, "--json", root)
	if code != 0 {
		t.Fatalf("exit %d; stderr:\n%s", code, stderr)
	}
	if !strings.Contains(out, `"matches": []`) {
		t.Fatalf("stdout:\n%s", out)
	}
}

func TestStatusWithoutCache(t *testing.T) {
	_, stderr, code := runCmd(t, "status", "--cache-dir", t.TempDir())
	if code != 1 || !strings.Contains(stderr, "krit play-sdk-index fetch") {
		t.Fatalf("exit %d; stderr:\n%s", code, stderr)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"fetch", "extra"}, {"status", "x"}, {"check", "a", "b"}} {
		if _, _, code := runCmd(t, args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}

func TestIsBuildScript(t *testing.T) {
	for name, want := range map[string]bool{
		"build.gradle": true, "build.gradle.kts": true, "deps.gradle": true,
		"settings.gradle": false, "settings.gradle.kts": false, "init.gradle": false,
		"Foo.kts": false, "gradle": false, "build.gradlew": false,
	} {
		if got := isBuildScript(name); got != want {
			t.Errorf("isBuildScript(%q) = %v, want %v", name, got, want)
		}
	}
}
