package scanner

import "testing"

func TestIsTestFileGradleConvention(t *testing.T) {
	InitTestPaths(nil, nil)
	t.Cleanup(func() { InitTestPaths(nil, nil) })

	for _, path := range []string{
		"a/src/commonTest/kotlin/X.kt",
		"a/src/nonWebTest/kotlin/X.kt",
		"a/src/testableTest/kotlin/X.kt",
		"a/src/dockerTest/kotlin/X.kt",
		"a/src/test/java/X.kt",
	} {
		if !IsTestFile(path) {
			t.Errorf("IsTestFile(%q) = false, want true", path)
		}
	}

	for _, path := range []string{
		"a/src/main/kotlin/com/x/TestHelper.kt",
		"a/src/main/kotlin/com/x/Foo.kt",
		"a/src/commonMain/kotlin/X.kt",
	} {
		if IsTestFile(path) {
			t.Errorf("IsTestFile(%q) = true, want false", path)
		}
	}
}

func TestIsTestFileGradleConventionRootRelative(t *testing.T) {
	InitTestPaths(nil, nil)
	t.Cleanup(func() { InitTestPaths(nil, nil) })

	if !IsTestFile("src/commonTest/kotlin/X.kt") {
		t.Fatal("expected root-relative commonTest source set to be a test file")
	}
	if !IsTestFile("src/nonWebTest/kotlin/X.kt") {
		t.Fatal("expected root-relative Test-suffixed source set to be a test file")
	}
	if IsTestFile("src/main/kotlin/X.kt") {
		t.Fatal("expected root-relative main source set to be a non-test file")
	}
}

func TestIsTestFileDefaults(t *testing.T) {
	InitTestPaths(nil, nil)
	if !IsTestFile("/repo/app/src/test/kotlin/FooTest.kt") {
		t.Fatal("expected default /test/ path to be test file")
	}
	if IsTestFile("/repo/app/src/main/kotlin/Foo.kt") {
		t.Fatal("expected main source path to be non-test")
	}
}

func TestInitTestPathsAdditive(t *testing.T) {
	InitTestPaths([]string{"/src/checks/"}, nil)
	t.Cleanup(func() { InitTestPaths(nil, nil) })
	if !IsTestFile("/repo/app/src/checks/kotlin/FooCheck.kt") {
		t.Fatal("expected configured path to be test file")
	}
	if !IsTestFile("/repo/app/src/test/kotlin/FooTest.kt") {
		t.Fatal("expected defaults to remain active")
	}
}

func TestInitTestPathsOverride(t *testing.T) {
	InitTestPaths([]string{"/src/checks/"}, []string{"/src/verify/"})
	t.Cleanup(func() { InitTestPaths(nil, nil) })
	if !IsTestFile("/repo/app/src/verify/kotlin/FooVerify.kt") {
		t.Fatal("expected override path to be test file")
	}
	if IsTestFile("/repo/app/src/test/kotlin/FooTest.kt") {
		t.Fatal("expected override to replace defaults")
	}
	if IsTestFile("/repo/app/src/checks/kotlin/FooCheck.kt") {
		t.Fatal("expected override to replace additive config")
	}
}

func TestIsTestFileOverrideSuppressesConvention(t *testing.T) {
	InitTestPaths(nil, []string{"/src/verify/"})
	t.Cleanup(func() { InitTestPaths(nil, nil) })

	path := "a/src/commonTest/kotlin/X.kt"
	if IsTestFile(path) {
		t.Fatal("expected override to suppress Gradle test source set convention")
	}

	InitTestPaths(nil, nil)
	if !IsTestFile(path) {
		t.Fatal("expected Gradle test source set convention after clearing override")
	}
}

func TestIsTestFile_VariantQualifiedTestSourceSets(t *testing.T) {
	InitTestPaths(nil, nil)
	t.Cleanup(func() { InitTestPaths(nil, nil) })

	for _, path := range []string{
		"apps/app/src/testDebug/java/com/example/FooTest.kt",
		"libs/x/src/testDebug/kotlin/Foo.kt",
		"libs/x/src/androidTestDebug/kotlin/Foo.kt",
		"src/testRelease/kotlin/Foo.kt",
	} {
		if !IsTestFile(path) {
			t.Errorf("%s is a test source set", path)
		}
	}
	for _, path := range []string{
		"libs/x/src/testimony/kotlin/Foo.kt",
		"libs/x/src/main/kotlin/Contest.kt",
		"libs/x/src/internal/kotlin/Foo.kt",
	} {
		if IsTestFile(path) {
			t.Errorf("%s is not a test source set", path)
		}
	}
}

// IsConfiguredTestPath matches only the markers the config set, not the defaults (#2229).
func TestIsConfiguredTestPath(t *testing.T) {
	InitTestPaths([]string{"/spec/", "/work/repo/fixtures/"}, nil)
	t.Cleanup(func() { InitTestPaths(nil, nil) })
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/work/repo/alpha/spec/Foo.kt", true},
		{"/work/repo/fixtures/Foo.kt", true},
		{"/work/repo/test-utils/src/main/Foo.kt", false},
		{"/work/repo/alpha/test/Foo.kt", false},
	} {
		root := "/work/repo"
		if got := IsConfiguredTestPath(root, tc.path, RootRelativePath(root, tc.path)); got != tc.want {
			t.Errorf("IsConfiguredTestPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
	InitTestPaths(nil, nil)
	if IsConfiguredTestPath("", "/work/repo/alpha/spec/Foo.kt", "/work/repo/alpha/spec/Foo.kt") {
		t.Error("no configured markers: want false")
	}
}
