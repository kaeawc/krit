package firchecks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// krit-fir compiles a generated root of a common source set as common only
// when the Gradle model lists it as generated (#1998), so the generated roots
// change verdicts: they are sent with every check request and keyed into the
// check fingerprint, and a target without them keeps the old shapes.
func TestGeneratedRootsReachTheRequestAndTheFingerprint(t *testing.T) {
	jar := filepath.Join(t.TempDir(), "krit-fir.jar")
	if err := os.WriteFile(jar, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	src := filepath.Join(root, "src", "commonMain", "kotlin")
	gen := filepath.Join(root, "out", "generated", "ksp", "metadata", "commonMain", "kotlin")
	file := filepath.Join(src, "A.kt")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("class A"), 0o644); err != nil {
		t.Fatal(err)
	}
	without := CompileTarget{JvmTarget: "17"}
	with := CompileTarget{JvmTarget: "17", GeneratedSourceDirs: []string{gen}}
	fingerprint := func(target CompileTarget) string {
		return CheckCacheFingerprint(root, []string{src, gen}, []string{file}, nil, jar, []string{"R"}, nil, FileFacts{}, target)
	}
	if fingerprint(without) == fingerprint(with) {
		t.Fatal("the generated roots do not change the check fingerprint")
	}
	if got := fingerprint(CompileTarget{JvmTarget: "17", GeneratedSourceDirs: []string{gen, gen}}); got != fingerprint(with) {
		t.Fatal("a duplicate generated root changed the check fingerprint")
	}
	// #2063 review: a model that lists no generated roots promotes none, while
	// unknown roots are judged by their paths, so the two must not share a key.
	knownEmpty := CompileTarget{JvmTarget: "17", GeneratedSourceDirs: []string{}}
	if fingerprint(without) == fingerprint(knownEmpty) {
		t.Fatal("a known empty generated-root list has the unknown list's check fingerprint")
	}
	if FirInvocationFingerprint(nil, jar, nil, nil, FileFacts{}, without) ==
		FirInvocationFingerprint(nil, jar, nil, nil, FileFacts{}, knownEmpty) {
		t.Fatal("a known empty generated-root list has the unknown list's invocation fingerprint")
	}
	if sameCompileTarget(without, with) || !sameCompileTarget(with, CompileTarget{JvmTarget: "17", GeneratedSourceDirs: []string{gen}}) {
		t.Fatal("sameCompileTarget ignores the generated roots")
	}
	if sameCompileTarget(without, knownEmpty) || !sameCompileTarget(knownEmpty, CompileTarget{JvmTarget: "17", GeneratedSourceDirs: []string{}}) {
		t.Fatal("sameCompileTarget does not tell known-empty generated roots from unknown ones")
	}

	for name, target := range map[string]CompileTarget{"with": with, "without": without, "known-empty": knownEmpty} {
		data, _, err := encodeCheckRequest(7, []fileRef{{Path: file}}, []string{src, gen}, nil, []string{"R"}, nil, FileFacts{}, target)
		if err != nil {
			t.Fatal(err)
		}
		var req struct {
			GeneratedSourceDirs []string `json:"generatedSourceDirs"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			t.Fatal(err)
		}
		want, wire := map[string][]string{"with": {gen}, "known-empty": {}}[name], `"generatedSourceDirs":null`
		if name == "known-empty" {
			wire = `"generatedSourceDirs":[]`
		}
		if !reflect.DeepEqual(req.GeneratedSourceDirs, want) {
			t.Errorf("%s: request generatedSourceDirs = %#v, want %#v", name, req.GeneratedSourceDirs, want)
		}
		if name != "with" && !strings.Contains(string(data), wire) {
			t.Errorf("%s: want %s in the request (unknown is null, none is []): %s", name, wire, data)
		}
	}
}

// The oracle's compilation can carry the --fir check only when both compile
// the same generated roots: the scan wires the model's into both targets.
func TestPrefetchRiderRequiresSameGeneratedRoots(t *testing.T) {
	p := newPrefetchProject(t)
	checker := p.opts.Checker.(*ProductionFirChecker)
	gen := filepath.Join(p.src, "generated")
	checker.GeneratedSourceDirs = []string{gen}
	prefetch := NewPrefetch(p.opts)
	if fmt.Sprint(prefetch.Rider(p.jar, []string{p.src}, []string{p.jar}, CompileTarget{GeneratedSourceDirs: []string{gen}})) == "<nil>" {
		t.Fatal("no rider for the checker's own generated roots")
	}
	if fmt.Sprint(prefetch.Rider(p.jar, []string{p.src}, []string{p.jar}, CompileTarget{})) != "<nil>" {
		t.Fatal("the oracle compiled without the generated roots but the check rode on it")
	}
}
