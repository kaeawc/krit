package rules

import (
	"path/filepath"
	"strings"
)

func inMocksFolder(file *File) bool {
	return strings.Contains(file.Path, string(filepath.Separator)+"mocks"+string(filepath.Separator))
}
