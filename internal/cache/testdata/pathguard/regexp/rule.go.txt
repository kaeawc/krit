package rules

import "regexp"

var generatedDirRe = regexp.MustCompile(`/gen(erated)?/`)

func isGeneratedSource(file *File) bool {
	return generatedDirRe.MatchString(file.Path)
}

func isBuildOutput(file *File) bool {
	ok, _ := regexp.MatchString(`/build/`, file.Path)
	return ok
}
