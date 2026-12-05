package gradlemodel

import (
	"slices"
	"testing"
)

func TestVariantNameComponents(t *testing.T) {
	if got := VariantNameComponents("freeStagingRelease", false); !slices.Equal(got, []string{"free", "freeStaging", "staging", "stagingRelease", "release"}) {
		t.Errorf("got %v", got)
	}
	if got := VariantNameComponents("debug", true); !slices.Equal(got, []string{"debug"}) {
		t.Errorf("got %v", got)
	}
	if got := VariantNameComponents("Release", false); len(got) != 0 {
		t.Errorf("a single word has no other components: %v", got)
	}
}

// A word that starts with a non-ASCII letter is lowercased by its first rune, not its first byte.
func TestVariantNameComponentsLowercasesTheFirstRune(t *testing.T) {
	if got := VariantNameComponents("éliteDebug", true); !slices.Equal(got, []string{"élite", "éliteDebug", "debug"}) {
		t.Errorf("got %q", got)
	}
	if got := VariantNameComponents("freeÉlite", false); !slices.Equal(got, []string{"free", "élite"}) {
		t.Errorf("got %q", got)
	}
}
