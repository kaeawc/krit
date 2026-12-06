package rules

import "path/filepath"

func inValuesFolder(file *File) bool {
	return filepath.Base(filepath.Dir(file.Path)) == "values"
}
