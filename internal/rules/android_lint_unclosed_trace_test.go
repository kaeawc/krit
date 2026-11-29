package rules

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/scanner"
)

// traceResult runs the UnclosedTrace search from the first beginSection() call of the Kotlin source.
func traceResult(t *testing.T, src string) int {
	t.Helper()
	path := filepath.Join(t.TempDir(), "T.kt")
	if err := os.WriteFile(path, []byte("package p\n\nimport android.os.Trace\n\n"+src), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := scanner.ParseFile(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	var begin uint32
	file.FlatWalkNodes(0, "call_expression", func(n uint32) {
		if begin == 0 && strings.HasPrefix(file.FlatNodeText(n), "Trace.beginSection") {
			begin = n
		}
	})
	fn, ok := traceEnclosingFunction(file, begin)
	if begin == 0 || !ok {
		t.Fatalf("no beginSection call in a function:\n%s", src)
	}
	g := buildTraceGraph(file, fn)
	return g.dfs(g.nodes[begin], tracePublic, 0, false)
}

func TestUnclosedTraceSearch(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"closed", `fun f() { Trace.beginSection("a"); Trace.endSection() }`, traceFoundNothing},
		{"missing end returns", `fun f() { Trace.beginSection("a"); println() }`, traceFoundReturn},
		{"throwing call before end", `fun f() { Trace.beginSection("a"); println(); Trace.endSection() }`, traceFoundException},
		{"safe same-file call", `fun w() {}
fun f() { Trace.beginSection("a"); w(); Trace.endSection() }`, traceFoundNothing},
		{"finally closes", `fun f() { Trace.beginSection("a"); try { println() } finally { Trace.endSection() } }`, traceFoundNothing},
		// UAST leaves a Kotlin break's target unresolved, so Lint's graph sends it to the method exit.
		{"kotlin break exits", `fun f(xs: List<Int>) { Trace.beginSection("a"); for (x in xs) { if (x > 1) break }; Trace.endSection() }`, traceFoundReturn},
		// A return through a try with a catch and a finally finds no handler in Lint's graph: the path ends.
		{"return through catch and finally", `fun f(a: Int) { try { Trace.beginSection("a"); if (a > 0) return } catch (e: Exception) { } finally { }; Trace.endSection() }`, traceFoundNothing},
		// Through a finally alone, Lint routes the return as a throw.
		{"return through finally", `fun f(a: Int) { try { Trace.beginSection("a"); if (a > 0) return } finally { }; Trace.endSection() }`, traceFoundException},
		{"isEnabled takes the then branch", `fun f() { if (Trace.isEnabled()) { Trace.beginSection("a") }; if (Trace.isEnabled()) { Trace.endSection() } }`, traceFoundNothing},
		{"suspends", `suspend fun f() { Trace.beginSection("a"); kotlinx.coroutines.delay(1); Trace.endSection() }`, traceFoundException},
		{"known suspend call", `import kotlinx.coroutines.delay
suspend fun f() { Trace.beginSection("a"); delay(1); Trace.endSection() }`, traceFoundSuspend},
		{"division throws", `fun f(a: Int, b: Int) { Trace.beginSection("a"); val c = a / b; Trace.endSection() }`, traceFoundException},
		{"addition is safe", `fun f(a: Int, b: Int) { Trace.beginSection("a"); val c = a + b; Trace.endSection() }`, traceFoundNothing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := traceResult(t, tc.src); got != tc.want {
				t.Errorf("result %d, want %d", got, tc.want)
			}
		})
	}
}
