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
