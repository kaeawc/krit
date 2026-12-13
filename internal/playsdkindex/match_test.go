package playsdkindex

import (
	"testing"

	"github.com/kaeawc/krit/internal/playsdkindex/snapshottest"
)

func sampleIndex(t *testing.T) *Index {
	t.Helper()
	idx, err := Decode(snapshottest.Encode(sampleSdks()...))
	if err != nil {
		t.Fatal(err)
	}
	return idx
}

type got struct {
	line     int
	artifact string
	version  string
}

func summarize(ms []Match) []got {
	out := make([]got, 0, len(ms))
	for _, m := range ms {
		out = append(out, got{m.Line, m.Artifact, m.Version})
	}
	return out
}

func equal(a, b []got) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestMatchCatalogReportsLibraryLine(t *testing.T) {
	src := `[versions]
ads = "1.0.0"

[libraries]
ads = { module = "com.example:ads", version.ref = "ads" }
ads-new = { group = "com.example", name = "ads", version = "2.0.0" }
legacy = "com.example:legacy:3.0"
other = "org.other:thing:1.0.0"
dynamic = "com.example:ads:1.+"

[libraries.ads-table]
module = "com.example:ads"
version = "1.1.0"
`
	ms, err := MatchCatalog(sampleIndex(t), "gradle/libs.versions.toml", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := []got{{5, "ads", "1.0.0"}, {7, "legacy", "3.0"}, {11, "ads", "1.1.0"}}
	if g := summarize(ms); !equal(g, want) {
		t.Fatalf("matches = %+v, want %+v", g, want)
	}
	for _, m := range ms {
		if m.Kind != DeclaredInCatalog || m.Path != "gradle/libs.versions.toml" {
			t.Fatalf("match = %+v", m)
		}
	}
	if !ms[0].Labels.PolicyIssue || ms[1].Deprecation == nil || !ms[2].Labels.SecurityIssue {
		t.Fatalf("labels lost: %+v", ms)
	}
}

func TestMatchCatalogRejectsInvalidTOML(t *testing.T) {
	if _, err := MatchCatalog(sampleIndex(t), "libs.versions.toml", []byte("[libraries\n")); err == nil {
		t.Fatal("invalid TOML accepted")
	}
}

func TestMatchBuildScriptKotlinAndGroovy(t *testing.T) {
	kts := `plugins { id("com.android.application") }

dependencies {
    implementation("com.example:ads:1.0.00")
    implementation("com.example:ads:1.0.0")
    // implementation("com.example:ads:1.1.0")
    /* api("com.example:legacy:3.0") */
    implementation("com.example:ads:2.0.0")
    implementation(libs.ads)
    testImplementation("com.example:legacy:3.0@aar")
}
`
	ms := MatchBuildScript(sampleIndex(t), "app/build.gradle.kts", kts)
	want := []got{{5, "ads", "1.0.0"}, {10, "legacy", "3.0"}}
	if g := summarize(ms); !equal(g, want) {
		t.Fatalf("kts matches = %+v, want %+v", g, want)
	}

	groovy := `dependencies {
    implementation 'com.example:ads:1.1.0'
    implementation group: 'com.example', name: 'ads', version: '1.0.0'
    implementation "com.example:ads:$adsVersion"
}
`
	ms = MatchBuildScript(sampleIndex(t), "app/build.gradle", groovy)
	want = []got{{2, "ads", "1.1.0"}, {3, "ads", "1.0.0"}}
	if g := summarize(ms); !equal(g, want) {
		t.Fatalf("groovy matches = %+v, want %+v", g, want)
	}
	if ms[0].Kind != DeclaredInBuildScript {
		t.Fatalf("kind = %s", ms[0].Kind)
	}
}

func TestMatchBuildScriptReportsEachDeclaringLine(t *testing.T) {
	src := `dependencies {
    debugImplementation("com.example:ads:1.0.0")
    releaseImplementation("com.example:ads:1.0.0")
}
`
	want := []got{{2, "ads", "1.0.0"}, {3, "ads", "1.0.0"}}
	if g := summarize(MatchBuildScript(sampleIndex(t), "build.gradle.kts", src)); !equal(g, want) {
		t.Fatalf("matches = %+v, want %+v", g, want)
	}
}

func TestConcreteVersion(t *testing.T) {
	for v, want := range map[string]bool{
		"1.0.0": true, "1.0.0-beta01": true, "": false, "1.+": false, "$v": false,
		"${v}": false, "[1.0,2.0)": false, "latest.release": false,
	} {
		if got := concreteVersion(v); got != want {
			t.Errorf("concreteVersion(%q) = %v, want %v", v, got, want)
		}
	}
}
