package rules

import "strings"

func inSampleCode(file *File) bool {
	return strings.Contains(strings.ToLower(file.Path), "sample")
}
