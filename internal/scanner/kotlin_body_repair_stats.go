package scanner

import (
	"context"
	"sync/atomic"
)

// BodyRepairStats counts the Kotlin same-line-body repair (closeSameLineBodies)
// for --perf, so a parser regression or a pathological file shows up instead of
// hiding inside the parse phase (#1916). A caller that wants the counts puts it
// on the parse context with WithBodyRepairStats; ParseKotlinFlat's other callers
// (LSP, MCP, the fixer, Gradle scripts) pass none and pay nothing. Safe for
// concurrent parse workers.
type BodyRepairStats struct {
	// Files is the number of ParseKotlinFlat calls that ran at least one
	// repair round.
	Files atomic.Int64
	// Rounds is the number of repair re-parses; each is kept (its error
	// extent beat the best tree so far) or discarded.
	Rounds    atomic.Int64
	Kept      atomic.Int64
	Discarded atomic.Int64
}

type bodyRepairStatsKey struct{}

// WithBodyRepairStats returns ctx carrying stats for every ParseKotlinFlat
// call made under it.
func WithBodyRepairStats(ctx context.Context, stats *BodyRepairStats) context.Context {
	return context.WithValue(ctx, bodyRepairStatsKey{}, stats)
}

func bodyRepairStatsFrom(ctx context.Context) *BodyRepairStats {
	if ctx == nil {
		return nil
	}
	stats, _ := ctx.Value(bodyRepairStatsKey{}).(*BodyRepairStats)
	return stats
}

// bodyRepairCounts tallies one ParseKotlinFlat call's repair rounds before
// they are added to the context's BodyRepairStats.
type bodyRepairCounts struct {
	kept, discarded int64
}

func (c *bodyRepairCounts) flush(ctx context.Context) {
	if c.kept+c.discarded == 0 {
		return
	}
	stats := bodyRepairStatsFrom(ctx)
	if stats == nil {
		return
	}
	stats.Files.Add(1)
	stats.Rounds.Add(c.kept + c.discarded)
	stats.Kept.Add(c.kept)
	stats.Discarded.Add(c.discarded)
}
