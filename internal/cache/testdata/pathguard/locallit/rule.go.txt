package rules

import "strings"

func inFixtureFolder(file *File) bool {
	marker := "/fixtures/"
	return strings.Contains(file.Path, marker)
}
