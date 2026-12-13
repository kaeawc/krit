package rules_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/pipeline"
)

const (
	mediaDescriptor = `<automotiveApp>
    <uses name="media" />
</automotiveApp>
`
	mediaAppBuild = `plugins { id("com.android.application") }
android { namespace = "com.example.media" }
`
	mediaMetaData = `<meta-data android:name="com.google.android.gms.car.application" android:resource="@xml/automotive_app_desc" />`
	mediaFilter   = `<intent-filter><action android:name="android.media.browse.MediaBrowserService" /></intent-filter>`
)

// mediaManifest builds a main manifest whose <application> starts on line 3, column 5.
func mediaManifest(appBody string) string {
	return `<manifest xmlns:android="http://schemas.android.com/apk/res/android">

    <application>
        ` + appBody + `
    </application>
</manifest>
`
}

// aPrefixed binds the prefix "a" to the Android namespace in place of "android".
func aPrefixed(manifest string) string {
	return strings.ReplaceAll(strings.Replace(manifest, "xmlns:android=", "xmlns:a=", 1), "android:", "a:")
}

// runMissingMediaBrowser writes files under a module directory and runs the rule on its src/main manifest,
// returning "line:col" positions.
func runMissingMediaBrowser(t *testing.T, files map[string]string) string {
	t.Helper()
	module := filepath.Join(t.TempDir(), "app")
	for name, body := range files {
		path := filepath.Join(module, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	manifestPath := filepath.Join(module, "src", "main", "AndroidManifest.xml")
	parsed, err := android.ParseManifestBytes([]byte(files["src/main/AndroidManifest.xml"]))
	if err != nil {
		t.Fatal(err)
	}
	m := pipeline.ConvertManifestForRules(android.ConvertManifest(parsed, manifestPath))
	findings := runManifestRule(findManifestRule(t, "MissingMediaBrowserServiceIntentFilter"), m)
	var out []string
	for _, f := range findings {
		if !strings.HasPrefix(f.Message, "Missing `intent-filter` for action `android.media.browse.MediaBrowserService`") {
			t.Errorf("unexpected message %q", f.Message)
		}
		out = append(out, fmt.Sprintf("%d:%d", f.Line, f.Col))
	}
	return strings.Join(out, ",")
}

func TestMissingMediaBrowserServiceIntentFilter(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"media descriptor without a browser service is reported at application", map[string]string{
			"src/main/AndroidManifest.xml":                mediaManifest(mediaMetaData + `<service android:name=".S" />`),
			"src/main/res/xml/automotive_app_desc.xml":    mediaDescriptor,
			"build.gradle.kts":                            mediaAppBuild,
			"src/main/res/xml/unrelated_media_descriptor": mediaDescriptor,
		}, "3:5"},
		{"no build script is treated as an app", map[string]string{
			"src/main/AndroidManifest.xml":             mediaManifest(mediaMetaData),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, "3:5"},
		{"descriptor in a qualified xml folder of another source set", map[string]string{
			"src/main/AndroidManifest.xml":                  mediaManifest(mediaMetaData),
			"src/debug/res/xml-v21/automotive_app_desc.xml": mediaDescriptor,
		}, "3:5"},
		{"meta-data inside a component counts too", map[string]string{
			"src/main/AndroidManifest.xml":             mediaManifest(`<activity android:name=".A">` + mediaMetaData + `</activity>`),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, "3:5"},
		{"browser action on a non-service component does not count", map[string]string{
			"src/main/AndroidManifest.xml":             mediaManifest(mediaMetaData + `<receiver android:name=".R">` + mediaFilter + `</receiver>`),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, "3:5"},
		{"service with the browser intent-filter", map[string]string{
			"src/main/AndroidManifest.xml":             mediaManifest(mediaMetaData + `<service android:name=".S">` + mediaFilter + `</service>`),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, ""},
		{"Android prefix declared on the action itself", map[string]string{
			"src/main/AndroidManifest.xml": mediaManifest(mediaMetaData + `<service android:name=".S"><intent-filter>` +
				`<action xmlns:a="http://schemas.android.com/apk/res/android" a:name="android.media.browse.MediaBrowserService" />` +
				`</intent-filter></service>`),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, ""},
		{"second Android prefix on the service beside the root android prefix", map[string]string{
			"src/main/AndroidManifest.xml": mediaManifest(mediaMetaData + `<service xmlns:a="http://schemas.android.com/apk/res/android" a:name=".S">` +
				`<intent-filter><action a:name="android.media.browse.MediaBrowserService" /></intent-filter></service>`),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, ""},
		{"meta-data under a prefix declared on the meta-data", map[string]string{
			"src/main/AndroidManifest.xml": mediaManifest(`<meta-data xmlns:b="http://schemas.android.com/apk/res/android" ` +
				`b:name="com.google.android.gms.car.application" b:resource="@xml/automotive_app_desc" />`),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, "3:5"},
		{"android prefix rebound to another namespace on the service", map[string]string{
			"src/main/AndroidManifest.xml": mediaManifest(mediaMetaData + `<service xmlns:android="urn:other" android:name=".S">` +
				mediaFilter + `</service>`),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, "3:5"},
		{"prefix bound on a sibling is out of scope", map[string]string{
			"src/main/AndroidManifest.xml": mediaManifest(mediaMetaData + `<activity xmlns:a="http://schemas.android.com/apk/res/android" a:name=".A" />` +
				`<service android:name=".S"><intent-filter><action a:name="android.media.browse.MediaBrowserService" /></intent-filter></service>`),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, "3:5"},
		{"library module", map[string]string{
			"src/main/AndroidManifest.xml":             mediaManifest(mediaMetaData),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
			"build.gradle.kts":                         `plugins { id("com.android.library") }`,
		}, ""},
		{"descriptor without media uses", map[string]string{
			"src/main/AndroidManifest.xml":             mediaManifest(mediaMetaData),
			"src/main/res/xml/automotive_app_desc.xml": "<automotiveApp>\n    <uses name=\"notification\" />\n</automotiveApp>\n",
		}, ""},
		{"namespaced name attribute is not Lint's name", map[string]string{
			"src/main/AndroidManifest.xml":             mediaManifest(mediaMetaData),
			"src/main/res/xml/automotive_app_desc.xml": `<automotiveApp xmlns:android="http://schemas.android.com/apk/res/android"><uses android:name="media" /></automotiveApp>`,
		}, ""},
		{"media descriptor the manifest does not register", map[string]string{
			"src/main/AndroidManifest.xml":        mediaManifest(mediaMetaData),
			"src/main/res/xml/other_desc.xml":     mediaDescriptor,
			"src/main/res/xml/automotive_app.xml": mediaDescriptor,
		}, ""},
		{"no car application meta-data", map[string]string{
			"src/main/AndroidManifest.xml":             mediaManifest(`<meta-data android:name="other" android:resource="@xml/automotive_app_desc" />`),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, ""},
		{"meta-data resource that is not an xml reference", map[string]string{
			"src/main/AndroidManifest.xml":             mediaManifest(`<meta-data android:name="com.google.android.gms.car.application" android:resource="@raw/automotive_app_desc" />`),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, ""},
		{"descriptor only in a test source set", map[string]string{
			"src/main/AndroidManifest.xml":                    mediaManifest(mediaMetaData),
			"src/androidTest/res/xml/automotive_app_desc.xml": mediaDescriptor,
			"src/test/res/xml/automotive_app_desc.xml":        mediaDescriptor,
		}, ""},
		{"manifest binding another prefix to the android namespace", map[string]string{
			"src/main/AndroidManifest.xml":             aPrefixed(mediaManifest(mediaMetaData)),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, "3:5"},
		{"browser service under another android prefix", map[string]string{
			"src/main/AndroidManifest.xml":             aPrefixed(mediaManifest(mediaMetaData + `<service android:name=".S">` + mediaFilter + `</service>`)),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, ""},
		{"unbound android prefix under another android prefix", map[string]string{
			"src/main/AndroidManifest.xml": strings.Replace(strings.Replace(mediaManifest(mediaMetaData+`<service android:name=".S">`+mediaFilter+`</service>`),
				"xmlns:android=", "xmlns:a=", 1), `<meta-data android:name="com.google.android.gms.car.application" android:resource=`, `<meta-data a:name="com.google.android.gms.car.application" a:resource=`, 1),
			"src/main/res/xml/automotive_app_desc.xml": mediaDescriptor,
		}, "3:5"},
		{"descriptor missing", map[string]string{
			"src/main/AndroidManifest.xml": mediaManifest(mediaMetaData),
		}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := runMissingMediaBrowser(t, c.files); got != c.want {
				t.Fatalf("findings %q, want %q", got, c.want)
			}
		})
	}
}
