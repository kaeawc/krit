package rules

import "strings"

func anyDemoSource(ctx *Context) bool {
	for _, src := range ctx.ParsedFiles {
		if strings.Contains(src.Path, "/demo/") {
			return true
		}
	}
	return false
}
