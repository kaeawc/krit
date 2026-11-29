package serve

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/daemon"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// funInterfaceRule reports an object literal of a fun interface declared in
// another file, so its verdict comes from the resolver's facts for that file.
const funInterfaceRule = "ObjectLiteralToLambda"

const (
	funInterfaceSource = "package demo\n\nfun interface Callback {\n    fun call()\n}\n"
	plainInterfaceText = "package demo\n\ninterface Callback {\n    fun call()\n}\n"
	callbackUseSource  = "package demo\n\nval cb = object : Callback {\n    override fun call() {}\n}\n"
)

// seedStaleTypeInfo stores type facts for path computed from variant, as an
// earlier request that read a since-edited file would leave them. The
// resident type-info cache is keyed by path alone.
func seedStaleTypeInfo(t *testing.T, state *daemonState, path, variant string) {
	t.Helper()
	parser := scanner.GetKotlinParser()
	tree, err := scanner.ParseKotlinFlat(context.Background(), parser, []byte(variant))
	scanner.PutKotlinParser(parser)
	if err != nil {
		t.Fatal(err)
	}
	info := typeinfer.IndexFileParallel(&scanner.File{
		Path: path, Language: scanner.LangKotlin, Content: []byte(variant),
		Lines: strings.Split(variant, "\n"), FlatTree: tree,
	})
	if info == nil {
		t.Fatal("no type info for the variant")
	}
	state.workspace.StoreFileTypeInfo(path, info)
}

// A no_cache request is the cold baseline warm requests are checked against,
// so it must not read the daemon's resident type facts, resolver or code
// index: they can come from a tree an earlier request read, which an
// in-process --no-cache scan never sees (#1947).
func TestAnalyzeProject_NoCacheSkipsResidentTypeFacts(t *testing.T) {
	socket, state := startServerForTest(t)
	pathB := writeKotlinFile(t, state.root, "Callback.kt", funInterfaceSource)
	writeKotlinFile(t, state.root, "Use.kt", callbackUseSource)
	seedStaleTypeInfo(t, state, pathB, plainInterfaceText)

	args := map[string]any{"no_fir": true, "no_type_oracle": true, "enable_rules": funInterfaceRule}
	if plain := callAnalyzeWire(t, socket, args); ruleFired(t, plain.Findings, funInterfaceRule) {
		t.Fatalf("the seeded type facts were not read by a plain request, so this test cannot see a no_cache request read them")
	}
	args["no_cache"] = true
	if res := callAnalyzeWire(t, socket, args); !ruleFired(t, res.Findings, funInterfaceRule) {
		t.Errorf("no_cache request used the stale resident type facts: %s did not fire on an object literal of a fun interface", funInterfaceRule)
	}
}

// buildProjectInput wiring per request: no_cache leaves out every piece of
// resident analysis state, and a plain request keeps it.
func TestBuildProjectInput_NoCacheResidentStateWiring(t *testing.T) {
	root := t.TempDir()
	state := newDaemonState(root)
	state.cachedConfig = config.NewConfig()
	t.Cleanup(state.closeParseCache)
	for _, tc := range []struct {
		name         string
		wire         string
		wantResident bool
	}{
		{"plain", `{}`, true},
		{"no-cache", `{"no_cache":true}`, false},
	} {
		var args daemon.AnalyzeProjectArgs
		if err := json.Unmarshal([]byte(tc.wire), &args); err != nil {
			t.Fatal(err)
		}
		args.Paths, args.NoFir, args.NoTypeOracle = []string{root}, true, true
		in, err := state.buildProjectInput(args, oracle.BackendFIR)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		h := in.Host
		attached := map[string]bool{
			"LibraryFactsCache":        h.LibraryFactsCache != nil,
			"CodeIndexCache":           h.CodeIndexCache != nil,
			"XMLFilesLoader":           h.XMLFilesLoader != nil,
			"ResolverCache":            h.ResolverCache != nil,
			"ResidentFileTypeInfo":     h.ResidentFileTypeInfo != nil,
			"CodeIndexSnapshotLoader":  h.CodeIndexSnapshotLoader != nil,
			"JavaSourceIndexCache":     h.JavaSourceIndexCache != nil,
			"ResolverFingerprintCache": h.ResolverFingerprintCache != nil,
			"GradleFindingsCache":      h.GradleFindingsCache != nil,
			"BundleOutput":             h.BundleOutput != nil,
			"ResidentBundle":           h.ResidentBundle != nil,
		}
		for field, got := range attached {
			if got != tc.wantResident {
				t.Errorf("%s: %s attached = %v, want %v", tc.name, field, got, tc.wantResident)
			}
		}
	}
}
