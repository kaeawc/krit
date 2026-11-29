package rules

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
		{"star-imported suspend call", `import kotlinx.coroutines.*
suspend fun f() { Trace.beginSection("a"); delay(1); Trace.endSection() }`, traceFoundSuspend},
		// A delay imported from another package is an ordinary call, which can throw.
		{"lookalike delay", `import com.example.other.delay
suspend fun f() { Trace.beginSection("a"); delay(1); Trace.endSection() }`, traceFoundException},
		{"unimported delay", `suspend fun f() { Trace.beginSection("a"); delay(1); Trace.endSection() }`, traceFoundException},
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

// traceScaleFile parses a Kotlin file of n top-level vals and five traced functions that each read all of them, the
// shape on which a whole-file walk per name read made the rule quadratic.
func traceScaleFile(tb testing.TB, n int) (*scanner.File, []uint32) {
	tb.Helper()
	var b strings.Builder
	b.WriteString("package p\n\nimport android.os.Trace\n\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "val v%d = %d\n", i, i)
	}
	for f := 0; f < 5; f++ {
		fmt.Fprintf(&b, "fun traced%d(): Int {\n    Trace.beginSection(\"s\")\n    var s = 0\n", f)
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "    s += v%d\n", i)
		}
		b.WriteString("    Trace.endSection()\n    return s\n}\n")
	}
	path := filepath.Join(tb.TempDir(), "Big.kt")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		tb.Fatal(err)
	}
	file, err := scanner.ParseFile(context.Background(), path)
	if err != nil {
		tb.Fatal(err)
	}
	var begins []uint32
	file.FlatWalkNodes(0, "call_expression", func(c uint32) {
		if strings.HasPrefix(file.FlatNodeText(c), "Trace.beginSection") {
			begins = append(begins, c)
		}
	})
	if len(begins) != 5 {
		tb.Fatalf("found %d beginSection calls, want 5", len(begins))
	}
	return file, begins
}

// traceSearchAll builds the graph and runs the search from every begin call, as check does per begin call.
func traceSearchAll(tb testing.TB, file *scanner.File, begins []uint32) {
	for _, begin := range begins {
		fn, ok := traceEnclosingFunction(file, begin)
		if !ok {
			tb.Fatal("beginSection outside a function")
		}
		g := buildTraceGraph(file, fn)
		if got := g.dfs(g.nodes[begin], tracePublic, 0, false); got != traceFoundNothing {
			tb.Fatalf("result %d, want nothing", got)
		}
	}
}

// The search's work grows linearly with the file: eight times the reads take about eight times as long, where a
// lookup that walks the file per read takes about 64 times as long. The fastest of a few runs keeps the ratio stable
// on a loaded machine.
func TestUnclosedTraceWorkIsLinear(t *testing.T) {
	fastest := func(n int) time.Duration {
		file, begins := traceScaleFile(t, n)
		best := time.Duration(1<<63 - 1)
		for i := 0; i < 5; i++ {
			start := time.Now()
			traceSearchAll(t, file, begins)
			if d := time.Since(start); d < best {
				best = d
			}
		}
		return best
	}
	small, large := fastest(150), fastest(1200)
	if ratio := float64(large) / float64(small); ratio > 24 {
		t.Errorf("8x the reads took %.1fx as long (%v vs %v); the search is not linear in the file", ratio, large, small)
	}
}

func BenchmarkUnclosedTraceSearch(b *testing.B) {
	file, begins := traceScaleFile(b, 3000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		traceSearchAll(b, file, begins)
	}
}
