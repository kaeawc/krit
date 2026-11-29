package scanner

import (
	"context"
	"testing"
)

// TestBodyRepairStatsCountRepairRounds: a body closed on the same line as its
// last member re-parses at least once and keeps a repaired tree; a clean file
// adds nothing; a context without stats changes nothing (#1916).
func TestBodyRepairStatsCountRepairRounds(t *testing.T) {
	parse := func(ctx context.Context, src string) {
		t.Helper()
		parser := GetKotlinParser()
		defer PutKotlinParser(parser)
		if _, err := ParseKotlinFlat(ctx, parser, []byte(src)); err != nil {
			t.Fatal(err)
		}
	}
	stats := &BodyRepairStats{}
	ctx := WithBodyRepairStats(context.Background(), stats)

	parse(ctx, "class Foo {\n    fun f() = 1\n}\n")
	if n := stats.Files.Load() + stats.Rounds.Load(); n != 0 {
		t.Fatalf("a clean file counted repairs: files=%d rounds=%d", stats.Files.Load(), stats.Rounds.Load())
	}

	parse(ctx, "class H { companion object { val X = 1 } }\n")
	files, rounds, kept, discarded := stats.Files.Load(), stats.Rounds.Load(), stats.Kept.Load(), stats.Discarded.Load()
	if files != 1 || rounds < 1 || kept < 1 || kept+discarded != rounds {
		t.Fatalf("files=%d rounds=%d kept=%d discarded=%d; want one file, at least one kept round, kept+discarded=rounds",
			files, rounds, kept, discarded)
	}

	parse(context.Background(), "class H { companion object { val X = 1 } }\n")
	if stats.Files.Load() != files {
		t.Fatal("a parse without stats on its context was counted")
	}
}
