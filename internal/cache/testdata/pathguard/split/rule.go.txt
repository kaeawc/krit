package rules

import (
	"path/filepath"
	"strings"
)

func sourceSetDir(file *File) string {
	parts := strings.Split(filepath.ToSlash(file.Path), "/")
	for i := len(parts) - 2; i > 0; i-- {
		if parts[i-1] == "src" {
			return strings.Join(parts[:i+1], "/")
		}
	}
	return ""
}
