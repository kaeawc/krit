package rules

import (
	"testing"

	"github.com/kaeawc/krit/internal/scanner"
)

func TestNewFeatureCheckerParsesEnforcement(t *testing.T) {
	for _, tc := range []struct {
		enforcement, class, method string
	}{
		{"androidx.webkit.WebViewFeature#isFeatureSupported", "androidx.webkit.WebViewFeature", "isFeatureSupported"},
		{"androidx.webkit.WebViewFeature#isStartupFeatureSupported(String, Context)", "androidx.webkit.WebViewFeature", "isStartupFeatureSupported"},
		{"com.example.Features.has(String)", "com.example.Features", "has"},
		{"has", "", "has"},
	} {
		c := newFeatureChecker("F", tc.enforcement)
		if c.class != tc.class || c.method != tc.method {
			t.Errorf("%q: got class %q method %q, want %q %q", tc.enforcement, c.class, c.method, tc.class, tc.method)
		}
	}
}

func TestWindowConstraint(t *testing.T) {
	atLeast6 := windowConstraint{">=", 6}
	if !atLeast6.atLeast(6) || atLeast6.atLeast(7) {
		t.Errorf("%v: atLeast(6) and not atLeast(7) expected", atLeast6)
	}
	// The else branch of `version < 6` proves at least 6.
	if got := (windowConstraint{"<=", 5}).not(); got != atLeast6 {
		t.Errorf("not(<= 5) = %v, want %v", got, atLeast6)
	}
	if (windowConstraint{"<=", 9}).atLeast(1) {
		t.Error("an upper bound proves no level")
	}
	if _, ok := (windowConstraint{"!=", 6}).minLevel(); ok {
		t.Error("`!= 6` has no lowest level krit prints")
	}
	if n, ok := (windowConstraint{"==", 9}).minLevel(); !ok || n != 9 || !(windowConstraint{"==", 9}).atLeast(6) {
		t.Errorf("`== 9` should prove level 6 and print 9, got %d %v", n, ok)
	}
}

func TestHalfBinaryTypePromotes(t *testing.T) {
	kotlin := &scanner.File{Language: scanner.LangKotlin}
	for _, tc := range []struct{ op, l, r, want string }{
		{"+", "short", "int", "int"},
		{"*", "short", "short", "int"},
		{"/", "short", "float", "float"},
		{"-", "long", "short", "long"},
		{"+", "short", "double", "double"},
		{"+", "java.lang.String", "short", "java.lang.String"},
		{"<<", "short", "int", "int"},
	} {
		if got, ok := halfBinaryType(kotlin, tc.op, tc.l, tc.r); !ok || got != tc.want {
			t.Errorf("%s %s %s = %q %v, want %q", tc.l, tc.op, tc.r, got, ok, tc.want)
		}
	}
	if _, ok := halfBinaryType(kotlin, "==", "short", "short"); ok {
		t.Error("a comparison is not arithmetic")
	}
}

// The generated tables hold what the rules depend on.
func TestLintAnnotationTables(t *testing.T) {
	// A WebViewFeature constant's value can differ from its name, and @RequiresFeature names the value.
	if v := lintWebViewFeatureValues["SPECULATIVE_LOADING"]; v != "SPECULATIVE_LOADING_STATUS" {
		t.Errorf("WebViewFeature.SPECULATIVE_LOADING = %q", v)
	}
	found := false
	for _, e := range lintRequiresFeatureAPIs["startSafeBrowsing"] {
		if e.Class == "androidx.webkit.WebViewCompat" && e.Static && e.Params == 2 && e.Feature == "START_SAFE_BROWSING" {
			found = true
		}
	}
	if !found {
		t.Error("WebViewCompat.startSafeBrowsing(Context, ValueCallback) is missing from lintRequiresFeatureAPIs")
	}
	found = false
	for _, e := range lintWindowSdkAPIs["getSupportedPostures"] {
		if e.Class == "androidx.window.layout.WindowInfoTracker" && !e.Static && e.Version == 6 {
			found = true
		}
	}
	if !found {
		t.Error("WindowInfoTracker.getSupportedPostures (level 6) is missing from lintWindowSdkAPIs")
	}
	if !lintHalfConstants["MAX_VALUE"] || len(lintHalfAPIs["toHalf"]) != 1 || lintHalfAPIs["toHalf"][0].Param != -1 {
		t.Error("android.util.Half's MAX_VALUE constant and toHalf return value should be @HalfFloat")
	}
}
