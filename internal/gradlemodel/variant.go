package gradlemodel

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// VariantNameComponents returns the source set names a variant or flavor-combination name is built
// from: every run of consecutive camelCase words, lowercased first (freeStagingRelease gives free,
// staging, release, freeStaging and stagingRelease). whole also includes the name itself.
func VariantNameComponents(name string, whole bool) []string {
	var words []string
	start := 0
	for i, r := range name {
		if i > 0 && unicode.IsUpper(r) {
			words = append(words, name[start:i])
			start = i
		}
	}
	if start < len(name) {
		words = append(words, name[start:])
	}
	var out []string
	for i := range words {
		for j := i + 1; j <= len(words); j++ {
			if !whole && i == 0 && j == len(words) {
				continue
			}
			c := strings.Join(words[i:j], "")
			first, size := utf8.DecodeRuneInString(c)
			out = append(out, string(unicode.ToLower(first))+c[size:])
		}
	}
	return out
}
