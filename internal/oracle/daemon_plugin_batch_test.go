package oracle

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestOpenPluginSessionSendsPayloadsAndReturnsTheID(t *testing.T) {
	var got daemonRequest
	d := pipeDaemon(t, func(req daemonRequest) string {
		got = req
		return fmt.Sprintf(`{"id":%d,"result":{"sessionId":"plugin-session-1"}}`, req.ID)
	})
	id, err := d.OpenPluginSession(PluginSessionRequest{
		RuleIDs:  []string{"R"},
		Payloads: PluginPayloads{CrossFile: &PluginCrossFileProfile{Declarations: []string{"a.B|class|B.kt|1|public"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if id != "plugin-session-1" {
		t.Errorf("id = %q", id)
	}
	if got.Method != openPluginSessionMethod {
		t.Errorf("method = %q", got.Method)
	}
	if _, ok := got.Params["crossFile"]; !ok {
		t.Errorf("params = %v, want crossFile", got.Params)
	}
	if _, ok := got.Params["gradle"]; ok {
		t.Errorf("params = %v, want no gradle payload", got.Params)
	}
}

// A krit-fir that predates sessions answers "Unknown command": the caller
// falls back, and later opens on the same daemon skip the probe.
func TestOpenPluginSessionOnAnOlderJarIsUnsupportedAndRemembered(t *testing.T) {
	calls := 0
	d := pipeDaemon(t, func(req daemonRequest) string {
		calls++
		return fmt.Sprintf(`{"id":%d,"error":"Unknown command: %s"}`, req.ID, req.Method)
	})
	for range 2 {
		if _, err := d.OpenPluginSession(PluginSessionRequest{}); !errors.Is(err, ErrPluginBatchUnsupported) {
			t.Fatalf("err = %v, want ErrPluginBatchUnsupported", err)
		}
	}
	if calls != 1 {
		t.Errorf("requests = %d, want 1", calls)
	}
}

func TestAnalyzePluginFilesSendsEveryFileAndKeepsCallerSpelling(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	relA, relB := filepath.Join("src", "A.kt"), filepath.Join("src", "B.kt")
	absA, absB := filepath.Join(dir, relA), filepath.Join(dir, relB)
	var got daemonRequest
	d := pipeDaemon(t, func(req daemonRequest) string {
		got = req
		return fmt.Sprintf(`{"id":%d,"result":{"findings":[{"file":%q,"line":1,"column":1,"ruleId":"R"}],`+
			`"ruleErrors":{%q:{"R":"boom"}},"fileErrors":{%q:"unparsable"}}}`, req.ID, absA, absB, absB)
	})
	out, err := d.AnalyzePluginFiles("s1", []PluginSourceFile{{Path: relA, Source: []byte("a")}, {Path: relB, Source: []byte("b")}}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != analyzePluginFilesMethod || got.Params["sessionId"] != "s1" {
		t.Errorf("request = %s %v", got.Method, got.Params)
	}
	files, _ := got.Params["files"].([]interface{})
	if len(files) != 2 {
		t.Fatalf("files = %v, want 2", got.Params["files"])
	}
	if first, _ := files[0].(map[string]interface{}); first["path"] != absA || first["source"] != "a" {
		t.Errorf("files[0] = %v, want %q with its source", first, absA)
	}
	if len(out.Findings) != 1 || out.Findings[0].File != relA {
		t.Errorf("findings = %+v, want file %q", out.Findings, relA)
	}
	if out.RuleErrors[relB]["R"] != "boom" || out.FileErrors[relB] != "unparsable" {
		t.Errorf("errors = %v %v, want keyed by %q", out.RuleErrors, out.FileErrors, relB)
	}
}

func TestAnalyzePluginFilesReportsALostSession(t *testing.T) {
	d := pipeDaemon(t, func(req daemonRequest) string {
		return fmt.Sprintf(`{"id":%d,"error":"Unknown plugin session: s1"}`, req.ID)
	})
	_, err := d.AnalyzePluginFiles("s1", []PluginSourceFile{{Path: "A.kt"}}, 1)
	if !errors.Is(err, ErrPluginSessionLost) {
		t.Fatalf("err = %v, want ErrPluginSessionLost", err)
	}
}

// The expected jar digests go with the load and the session request, and are left out when there are none.
func TestPluginRequestsSendExpectedJarDigests(t *testing.T) {
	var got []daemonRequest
	d := pipeDaemon(t, func(req daemonRequest) string {
		got = append(got, req)
		if req.Method == openPluginSessionMethod {
			return fmt.Sprintf(`{"id":%d,"result":{"sessionId":"s"}}`, req.ID)
		}
		return fmt.Sprintf(`{"id":%d,"result":{"rules":[]}}`, req.ID)
	})
	jar := filepath.Join(t.TempDir(), "rules.jar")
	if _, err := d.ListPlugins([]string{jar}, []string{"abc"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.OpenPluginSession(PluginSessionRequest{Jars: []string{jar}, JarDigests: []string{"abc"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ListPlugins([]string{jar}, nil); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, true, false} {
		digests, ok := got[i].Params["jarDigests"]
		if ok != want {
			t.Fatalf("request %d (%s) params = %v, want jarDigests=%v", i, got[i].Method, got[i].Params, want)
		}
		if ok && fmt.Sprint(digests) != "[abc]" {
			t.Errorf("request %d jarDigests = %v, want [abc]", i, digests)
		}
	}
}
