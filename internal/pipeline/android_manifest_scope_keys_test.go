package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

const (
	scopeCatalogRel = "gradle/libs.versions.toml"
	scopeManifest   = "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" package=\"com.example\">\n    <application android:allowBackup=\"false\" />\n</manifest>\n"
)

func scopeBuild(targetSdk int) string {
	return fmt.Sprintf("plugins {\n    alias(libs.plugins.mod)\n}\n\nandroid {\n    defaultConfig {\n        minSdk = 21\n        targetSdk = %d\n    }\n}\n", targetSdk)
}

func scopeCatalog(pluginID string) string {
	return "[plugins]\nmod = { id = \"" + pluginID + "\", version = \"8.5.0\" }\n"
}

// scopeModules are the modules of the scoping fixture, each an app whose manifest DataExtractionRules reports.
var scopeModules = []string{"alpha", "bravo", "charlie"}

func scopeManifestRel(module string) string { return module + "/src/main/AndroidManifest.xml" }

func newScopeProject(t *testing.T) (*manifestSourceProject, *android.Project) {
	t.Helper()
	p := &manifestSourceProject{t: t, dir: t.TempDir()}
	p.write("settings.gradle.kts", "include(\":alpha\", \":bravo\", \":charlie\")\n")
	p.write(scopeCatalogRel, scopeCatalog("com.android.application"))
	project := &android.Project{GradlePaths: []string{p.path("settings.gradle.kts")}}
	for _, m := range scopeModules {
		p.write(m+"/build.gradle.kts", scopeBuild(33))
		p.write(scopeManifestRel(m), scopeManifest)
		p.write(m+"/src/main/res/values/strings.xml", "<resources><string name=\"name\">"+m+"</string></resources>\n")
		project.ManifestPaths = append(project.ManifestPaths, p.path(scopeManifestRel(m)))
		project.GradlePaths = append(project.GradlePaths, p.path(m+"/build.gradle.kts"))
		project.ResDirs = append(project.ResDirs, p.path(m+"/src/main/res"))
	}
	return p, project
}

// runScopeManifestPhase runs the manifest phase once and returns its findings, rendered, and which manifests missed
// the per-manifest cache. A run whose manifest-bundle key hits reports no misses.
func runScopeManifestPhase(t *testing.T, project *android.Project, active []*api.Rule, cacheDir string) ([]string, []string) {
	t.Helper()
	return runScopeManifestPhaseWith(t, project, active, cacheDir, nil)
}

// runScopeManifestPhaseWith is runScopeManifestPhase with setup applied to the phase input before it runs.
func runScopeManifestPhaseWith(t *testing.T, project *android.Project, active []*api.Rule, cacheDir string, setup func(*AndroidInput)) ([]string, []string) {
	t.Helper()
	hashutil.ResetDefault()
	writer := scanner.NewAndroidCacheWriter(2)
	in := AndroidInput{
		Project:        project,
		ActiveRules:    active,
		Dispatcher:     rules.NewDispatcher(active, nil),
		RuleHash:       "test-rule-hash",
		LibraryFactsFP: "test-lf",
	}
	if cacheDir != "" {
		in.CacheDir, in.CacheWriter = cacheDir, writer
	}
	if setup != nil {
		setup(&in)
	}
	var missed []string
	collector := scanner.NewFindingCollector(0)
	manifests := &parsedManifests{}
	_, _, stats := (AndroidPhase{}).runManifestPhase(in, manifests, collector)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if cacheDir != "" {
		// The phase parses exactly the manifests whose per-manifest key missed.
		for _, path := range project.ManifestPaths {
			if _, ok := manifests.byKey[path]; ok {
				missed = append(missed, filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path)))))
			}
		}
		if len(missed) != stats.misses {
			t.Fatalf("parsed manifests %v, but the phase counted %d misses", missed, stats.misses)
		}
	}
	cols := collector.Columns()
	var rendered []string
	for row := range cols.Len() {
		rendered = append(rendered, fmt.Sprintf("%s:%d:%d %s", cols.FileAt(row), cols.LineAt(row), cols.ColumnAt(row), cols.RuleAt(row)))
	}
	slices.Sort(rendered)
	return rendered, missed
}

// Each manifest's cache key covers the build script and catalogs its own module's lookup reads, its own module's
// res, and nothing of the other modules (#1960). Editing one module's build script or res misses that module's
// manifest alone; a catalog every script's aliases resolve through, or a settings edit that changes the catalogs it
// imports, misses every manifest. Warm findings match a cache-free run after every edit.
func TestManifestKeys_ScopedToTheirModule(t *testing.T) {
	rule := registeredRule(t, "DataExtractionRules")
	active := []*api.Rule{rule}
	p, project := newScopeProject(t)
	cacheDir := filepath.Join(p.dir, ".krit", "android-findings-cache")
	all := append([]string(nil), scopeModules...)
	if got, _ := runScopeManifestPhase(t, project, active, ""); len(got) != 3 {
		t.Fatalf("cold cache-free findings = %v, want one per module", got)
	}
	if _, missed := runScopeManifestPhase(t, project, active, cacheDir); !slices.Equal(missed, all) {
		t.Fatalf("cold run missed %v, want %v", missed, all)
	}
	for _, edit := range []struct {
		name, rel, body string
		want            []string
	}{
		{"one module's build script", "alpha/build.gradle.kts", scopeBuild(30), []string{"alpha"}},
		{"one module's res", "bravo/src/main/res/values/strings.xml", "<resources><string name=\"name\">edited</string></resources>\n", []string{"bravo"}},
		{"one module's manifest", scopeManifestRel("charlie"), scopeManifest + "<!-- edited -->\n", []string{"charlie"}},
		{"the shared catalog", scopeCatalogRel, scopeCatalog("com.android.library"), all},
		{"settings importing another catalog", "settings.gradle.kts",
			"include(\":alpha\", \":bravo\", \":charlie\")\n\ndependencyResolutionManagement {\n    versionCatalogs {\n        create(\"libs\") {\n            from(files(\"gradle/apps.versions.toml\"))\n        }\n    }\n}\n", all},
	} {
		if edit.rel == "settings.gradle.kts" {
			p.write("gradle/apps.versions.toml", scopeCatalog("com.android.application"))
		}
		p.write(edit.rel, edit.body)
		want, _ := runScopeManifestPhase(t, project, active, "")
		got, missed := runScopeManifestPhase(t, project, active, cacheDir)
		if !slices.Equal(missed, edit.want) {
			t.Errorf("edit of %s: missed %v, want %v", edit.name, missed, edit.want)
		}
		if !slices.Equal(got, want) {
			t.Errorf("edit of %s: warm findings %v, cache-free %v", edit.name, got, want)
		}
		if got, missed := runScopeManifestPhase(t, project, active, cacheDir); len(missed) != 0 || !slices.Equal(got, want) {
			t.Errorf("edit of %s: second warm run missed %v with findings %v, want no misses and %v", edit.name, missed, got, want)
		}
	}
}

// RtlEnabledManifest reads the module SDK levels through android.ResolveSDKLevels, which walks up past the module's
// build script when that declares none. With the rule active, a nested module's manifest key covers the enclosing
// module's build script that walk reaches; without it, editing that script leaves the key alone (#1960).
func TestManifestKeys_CoverSDKLevelWalkOnlyForSDKLevelRules(t *testing.T) {
	const (
		outerRel = "outer/build.gradle.kts"
		innerRel = "outer/inner/build.gradle.kts"
	)
	p := &manifestSourceProject{t: t, dir: t.TempDir()}
	p.write(outerRel, "android {\n    defaultConfig {\n        minSdk = 15\n    }\n}\n")
	p.write(innerRel, "plugins {\n    id(\"com.android.library\")\n}\n")
	p.write("outer/inner/src/main/AndroidManifest.xml", scopeManifest)
	manifest := p.path("outer/inner/src/main/AndroidManifest.xml")
	project := &android.Project{ManifestPaths: []string{manifest}}
	for _, test := range []struct {
		rule string
		want bool
	}{
		{"RtlEnabledManifest", true},
		{"ObsoleteSdkIntManifest", true},
		{"DataExtractionRules", false},
	} {
		in := AndroidInput{Project: project, ActiveRules: []*api.Rule{registeredRule(t, test.rule)}}
		hashutil.ResetDefault()
		before := in.newManifestKeyScope("").fingerprint(manifest)
		p.write(outerRel, "android {\n    defaultConfig {\n        minSdk = 21\n    }\n}\n")
		hashutil.ResetDefault()
		after := in.newManifestKeyScope("").fingerprint(manifest)
		if moved := before != after; moved != test.want {
			t.Errorf("%s: editing the enclosing module's build script moved the key = %v, want %v", test.rule, moved, test.want)
		}
		p.write(outerRel, "android {\n    defaultConfig {\n        minSdk = 15\n    }\n}\n")
	}
}

const (
	resXMLManifest     = "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" package=\"com.example\">\n    <application android:allowBackup=\"false\" android:networkSecurityConfig=\"@xml/net\" android:localeConfig=\"@xml/locales\" />\n</manifest>\n"
	resXMLBadNet       = "<network-security-config>\n    <domain-config>\n        <domain>example.com</domain>\n        <pin-set />\n    </domain-config>\n</network-security-config>\n"
	resXMLGoodNet      = "<network-security-config>\n    <base-config />\n</network-security-config>\n"
	resXMLLocales      = "<locale-config />\n"
	resXMLAutoManifest = "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\" package=\"com.example\">\n    <application>\n        <meta-data android:name=\"com.google.android.gms.car.application\" android:resource=\"@xml/auto\" />\n    </application>\n</manifest>\n"
	resXMLAutoMedia    = "<automotiveApp>\n    <uses name=\"media\" />\n</automotiveApp>\n"
	resXMLAutoSms      = "<automotiveApp>\n    <uses name=\"sms\" />\n</automotiveApp>\n"
)

// NetworkSecurityConfig, LocaleConfigMissing and MissingIntentFilterForMediaSearch read res/xml files of source sets beside the manifest's, test ones
// included, so a manifest key covers them when one of those rules is active and only then (#2224). A warm run after
// the edit misses that manifest alone and reports what a cache-free run reports.
func TestManifestKeys_CoverTestSourceSetResXML(t *testing.T) {
	const (
		netRel     = "alpha/src/test/res/xml/net.xml"
		localesRel = "alpha/src/androidTest/res/xml/locales.xml"
		autoRel    = "alpha/src/test/res/xml/auto.xml"
	)
	for _, test := range []struct {
		rule, rel, edit, manifest string
	}{
		{"NetworkSecurityConfig", netRel, resXMLGoodNet, resXMLManifest},
		{"LocaleConfigMissing", localesRel, "", resXMLManifest},
		{"MissingIntentFilterForMediaSearch", autoRel, resXMLAutoSms, resXMLAutoManifest},
	} {
		t.Run(test.rule, func(t *testing.T) {
			p, project := newScopeProject(t)
			p.write(scopeManifestRel("alpha"), test.manifest)
			p.write(netRel, resXMLBadNet)
			p.write(localesRel, resXMLLocales)
			p.write(autoRel, resXMLAutoMedia)
			active := []*api.Rule{registeredRule(t, test.rule)}
			cacheDir := filepath.Join(p.dir, ".krit", "android-findings-cache")
			cold, _ := runScopeManifestPhase(t, project, active, cacheDir)
			if test.rule != "LocaleConfigMissing" && len(cold) == 0 {
				t.Fatalf("cold findings empty, want the res/xml file's finding reported")
			}
			if test.edit == "" {
				if err := os.Remove(p.path(test.rel)); err != nil {
					t.Fatal(err)
				}
			} else {
				p.write(test.rel, test.edit)
			}
			want, _ := runScopeManifestPhase(t, project, active, "")
			if slices.Equal(want, cold) {
				t.Fatalf("edit left findings %v unchanged, so it proves nothing", cold)
			}
			got, missed := runScopeManifestPhase(t, project, active, cacheDir)
			if !slices.Equal(missed, []string{"alpha"}) {
				t.Errorf("missed %v, want [alpha]", missed)
			}
			if !slices.Equal(got, want) {
				t.Errorf("warm findings %v, cache-free %v", got, want)
			}
		})
	}

	t.Run("other rules leave the key alone", func(t *testing.T) {
		p, project := newScopeProject(t)
		p.write(netRel, resXMLBadNet)
		manifest := project.ManifestPaths[0]
		in := AndroidInput{Project: project, ActiveRules: []*api.Rule{registeredRule(t, "DataExtractionRules")}}
		hashutil.ResetDefault()
		before := in.newManifestKeyScope("").fingerprint(manifest)
		p.write(netRel, resXMLGoodNet)
		hashutil.ResetDefault()
		if after := in.newManifestKeyScope("").fingerprint(manifest); after != before {
			t.Errorf("editing a test res/xml file moved the key of a project without the res/xml rules")
		}
	})
}
