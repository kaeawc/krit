package oracle

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/gradlemodel"
)

// compileAssociateJar compiles a library that declares an internal function
// into a class jar, with the Kotlin compiler bundled in the krit-fir jar.
func compileAssociateJar(t *testing.T, firJar, dir string) string {
	t.Helper()
	java, err := JavaPath()
	if err != nil {
		t.Skipf("java not found: %v", err)
	}
	src := filepath.Join(dir, "lib-src", "Lib.kt")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("package lib\n\ninternal fun secret(): String = \"s\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	jar := filepath.Join(dir, "lib.jar")
	cmd := exec.Command(java, "-cp", firJar, "org.jetbrains.kotlin.cli.jvm.K2JVMCompiler", src,
		"-d", jar, "-no-stdlib", "-no-reflect", "-classpath", firJar, "-module-name", "lib")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile associate: %v\n%s", err, out)
	}
	return jar
}

// probeFacts runs a one-shot oracle over a test source set that calls the
// associate's internal function and returns the probe file's facts.
func probeFacts(t *testing.T, firJar, dir, libJar string, kt gradlemodel.KotlinSettings) *File {
	t.Helper()
	srcDir := filepath.Join(dir, "src", "test", "kotlin")
	probe := filepath.Join(srcDir, "t", "UsesSecretTest.kt")
	if err := os.MkdirAll(filepath.Dir(probe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(probe, []byte("package t\n\nfun probe(): Int = lib.secret().length\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "oracle.json")
	opts := InvocationOptions{Backend: BackendFIR, Classpath: []string{libJar}, Kotlin: kt}
	if _, err := InvokeWithFilesWithOptions(firJar, []string{srcDir}, out, "", false, opts); err != nil {
		t.Fatalf("oracle: %v", err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var data Data
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("decode oracle output: %v", err)
	}
	for path, file := range data.Files {
		if filepath.Base(path) == "UsesSecretTest.kt" {
			return file
		}
	}
	t.Fatalf("no facts for the probe file: %s", raw)
	return nil
}

func resolvesSecret(file *File) bool {
	for _, expr := range file.Expressions {
		if expr.CallTargetResolved && strings.HasSuffix(expr.CallTarget, "secret") && !strings.Contains(expr.Type, "ERROR") {
			return true
		}
	}
	return false
}

func errorDiagnostics(file *File) []string {
	var errs []string
	for _, d := range file.Diagnostics {
		if d.Severity == "ERROR" {
			errs = append(errs, d.FactoryName+": "+d.Message)
		}
	}
	return errs
}

func requireFriendPathJar(t *testing.T) string {
	t.Helper()
	firJar := findKritFirJar()
	if firJar == "" {
		t.Skip("krit-fir.jar not found — skipping real oracle integration test")
	}
	if !JarSupportsFriendPaths(firJar) {
		t.Skip("krit-fir.jar predates --friend-path; rebuild it")
	}
	t.Setenv("HOME", t.TempDir())
	return firJar
}

// Pins that a one-shot oracle launch with the source set's friend jars
// (#2199) resolves a test source set's call to its associate's internal
// function. It guards resolution only: the oracle resolves invisible
// references and drops ERROR diagnostics, so the same facts come back
// without the friends. FriendPathsFlagTest covers the flag itself.
func TestIntegration_OneShotOracleResolvesAssociateInternals(t *testing.T) {
	firJar := requireFriendPathJar(t)
	dir := t.TempDir()
	libJar := compileAssociateJar(t, firJar, dir)

	friend := probeFacts(t, firJar, filepath.Join(dir, "friend"), libJar, gradlemodel.KotlinSettings{FriendPaths: []string{libJar}})
	if errs := errorDiagnostics(friend); len(errs) > 0 {
		t.Fatalf("with the friend jar the probe must compile cleanly: %v", errs)
	}
	if !resolvesSecret(friend) {
		t.Fatalf("with the friend jar lib.secret() must resolve: %+v", friend.Expressions)
	}
}

// A daemon launched with the source set's friend jars (#2199) answers a
// request that carries the same friendPaths from the session it started
// with. Before, the launch dropped them and the first request rebuilt the
// whole session.
func TestIntegration_DaemonLaunchedWithFriendsDoesNotRebuildForThem(t *testing.T) {
	firJar := requireFriendPathJar(t)
	java, err := JavaPath()
	if err != nil {
		t.Skipf("java not found: %v", err)
	}
	dir := t.TempDir()
	libJar := compileAssociateJar(t, firJar, dir)
	srcDir := filepath.Join(dir, "src", "test", "kotlin")
	probe := filepath.Join(srcDir, "t", "UsesSecretTest.kt")
	if err := os.MkdirAll(filepath.Dir(probe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(probe, []byte("package t\n\nfun probe(): Int = lib.secret().length\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	kt := gradlemodel.KotlinSettings{FriendPaths: []string{libJar}}
	cmd := exec.Command(java, appendDaemonJarArgsKT(nil, firJar, []string{srcDir}, []string{libJar}, kt, "--daemon")...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 0, 1<<20), 64<<20)
	readLine := func() string {
		t.Helper()
		if !lines.Scan() {
			t.Fatalf("daemon closed stdout: %v\n%s", lines.Err(), stderr.String())
		}
		return lines.Text()
	}
	if ready := readLine(); !strings.Contains(ready, `"ready":true`) {
		t.Fatalf("daemon not ready: %s\n%s", ready, stderr.String())
	}

	request, err := json.Marshal(map[string]any{
		"id": 1, "command": "analyzeFiles", "files": []string{probe}, "friendPaths": []string{AbsolutePath(libJar)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(stdin, "%s\n", request); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result *Data `json:"result"`
	}
	raw := readLine()
	if err := json.Unmarshal([]byte(raw), &response); err != nil || response.Result == nil {
		t.Fatalf("decode daemon response (%v): %s", err, raw)
	}
	if _, err := fmt.Fprintln(stdin, `{"id":2,"command":"shutdown"}`); err != nil {
		t.Fatal(err)
	}
	readLine()
	_ = stdin.Close()
	_ = cmd.Wait()

	if strings.Contains(stderr.String(), "krit-fir: session rebuilt") {
		t.Fatalf("a daemon launched with the friend jar must not rebuild for the same friendPaths:\n%s", stderr.String())
	}
	for path, file := range response.Result.Files {
		if filepath.Base(path) == "UsesSecretTest.kt" {
			if !resolvesSecret(file) {
				t.Fatalf("lib.secret() must resolve in the daemon: %+v", file.Expressions)
			}
			return
		}
	}
	t.Fatalf("no facts for the probe file: %s", raw)
}
