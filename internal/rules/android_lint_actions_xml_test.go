package rules_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/kaeawc/krit/internal/android"
)

// actionsXMLFindings writes files under a temp module and runs ValidActionsXml on its src/main/res, returning
// sorted `file:line:col: message` lines with paths relative to res/xml.
func actionsXMLFindings(t *testing.T, files map[string]string) []string {
	t.Helper()
	module := t.TempDir()
	for name, content := range files {
		path := filepath.Join(module, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	resDir := filepath.Join(module, "src", "main", "res")
	rule := findResourceRule(t, "ValidActionsXml")
	var got []string
	for _, f := range runResourceRule(rule, &android.ResourceIndex{ResDirs: []string{resDir}}) {
		rel, _ := filepath.Rel(filepath.Join(resDir, "xml"), f.File)
		got = append(got, fmt.Sprintf("%s:%d:%d: %s", rel, f.Line, f.Col, f.Message))
	}
	sort.Strings(got)
	return got
}

const actionsAppBuild = `plugins { id("com.android.application") }
android { namespace = "com.example" }
`

const actionsLibraryBuild = `plugins { id("com.android.library") }
android { namespace = "com.example" }
`

const actionsManifest = `<manifest xmlns:android="http://schemas.android.com/apk/res/android">
    <application>
        <activity android:name=".MainActivity" />
    </application>
</manifest>
`

const actionsRegisteredManifest = `<manifest xmlns:android="http://schemas.android.com/apk/res/android">
    <application>
        <activity android:name=".MainActivity" />
        <meta-data android:name="com.google.android.actions" android:resource="@xml/actions" />
    </application>
</manifest>
`

// The positions and messages follow ActionsXmlDetector's: tag name for a wrong parent or nesting, the element (its
// tag name when it has children, else its `<`) for a missing attribute, the attribute for a duplicate or a reference,
// and the value for the URL template and locales.
func TestValidActionsXmlStructure(t *testing.T) {
	got := actionsXMLFindings(t, map[string]string{
		"build.gradle.kts":             actionsAppBuild,
		"src/main/AndroidManifest.xml": actionsRegisteredManifest,
		"src/main/res/xml/actions.xml": `<actions supportedLocales="en,en-US,e,x">
    <action intentName="a.OPEN">
        <fulfillment urlTemplate="https://e.com/{feature}{?query,page}">
            <parameter-mapping intentParameter="feature" urlParameter="feature" />
            <parameter-mapping intentParameter="feature" urlParameter="other" />
            <parameter-mapping intentParameter="extra" urlParameter="unknown" />
        </fulfillment>
        <parameter name="feature" />
        <parameter name="feature" />
    </action>
    <action>
        <fulfillment urlTemplate="https://e.com" />
    </action>
    <action intentName="a.ORDER">
        <parameter name="order" />
    </action>
    <action intentName="a.TAXI">
        <fulfillment urlTemplate="@string/template">
            <parameter-mapping intentParameter="dropoff" urlParameter="dropoff" required="true" />
        </fulfillment>
    </action>
    <action intentName="a.EXERCISE">
        <parameter-mapping intentParameter="name" urlParameter="name" />
        <fulfillment urlTemplate="https://e.com" />
    </action>
    <action intentName="a.NESTED">
        <action intentName="a.INNER" />
    </action>
    <action intentName="a.MISSING">
        <fulfillment urlTemplate="https://e.com/{id}">
            <parameter-mapping urlParameter="id" />
        </fulfillment>
        <parameter>
            <entity-set-reference />
        </parameter>
    </action>
</actions>
`,
		"src/main/res/xml/stray.xml": `<action intentName="a.OPEN" />
`,
		"src/main/res/xml/misplaced.xml": `<actions>
    <parameter name="p" />
    <action intentName="a.SKIPPED" />
</actions>
`,
	})
	want := []string{
		"actions.xml:11:6: Missing required attribute `intentName`",
		"actions.xml:14:6: `<action>` must declare a `<fulfillment>` or a `<parameter>` with an `<entity-set-reference>`",
		"actions.xml:17:6: At least one <fulfillment> `urlTemplate` must not be required",
		"actions.xml:18:22: `urlTemplate` must be a value, not a reference",
		"actions.xml:19:13: The parameter `dropoff` is not present in the `urlTemplate`",
		"actions.xml:1:37: Invalid BCP-47 locale qualifier `e`",
		"actions.xml:23:10: `<parameter-mapping>` must be inside `<fulfillment>`",
		"actions.xml:27:10: Nesting `<action>` is not allowed",
		"actions.xml:30:35: The parameter id is not defined as a `<parameter-mapping>` element below",
		"actions.xml:31:13: Missing required attribute `intentParameter`",
		"actions.xml:33:10: Missing required attribute `name`",
		"actions.xml:3:35: The parameters query and page are not defined as `<parameter-mapping>` elements below",
		"actions.xml:5:32: `<fulfillment>` contains two `<parameter-mapping>` elements with the same intentParameter, `feature`",
		"actions.xml:6:13: The parameter `unknown` is not present in the `urlTemplate`",
		"actions.xml:9:20: `<action>` contains two `<parameter>` elements with the same name, `feature`",
		"misplaced.xml:2:6: `<parameter>` must be inside `<action>`",
		"stray.xml:1:2: `<action>` must be inside `<actions>`",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("findings:\n%s\nwant:\n%s", lines(got), lines(want))
	}
}

func lines(s []string) string {
	out := ""
	for _, l := range s {
		out += "  " + l + "\n"
	}
	return out
}

// A valid descriptor is reported only when the app's manifest does not register it; a library, a registered
// descriptor, a manifest whose <application> has no children and a descriptor with other problems are not.
func TestValidActionsXmlRegistration(t *testing.T) {
	valid := `<actions>
    <action intentName="a.OPEN">
        <parameter name="feature">
            <entity-set-reference urlFilter="https://e.com/{feature}" />
        </parameter>
        <fulfillment urlTemplate="https://e.com/{feature}{?url}">
            <parameter-mapping intentParameter="feature" urlParameter="feature" required="true" />
        </fulfillment>
        <fulfillment urlTemplate="https://e.com/{+url}" />
    </action>
</actions>
`
	unregistered := []string{"actions.xml:1:2: This action resource should be registered in the manifest under the " +
		"`<application>` tag as `<meta-data android:name=\"com.google.android.actions\" android:resource=\"@xml/actions\" />`"}
	for _, test := range []struct {
		name, build, manifest, actions string
		want                           []string
	}{
		{"unregistered app", actionsAppBuild, actionsManifest, valid, unregistered},
		{"registered app", actionsAppBuild, actionsRegisteredManifest, valid, nil},
		{"library", actionsLibraryBuild, actionsManifest, valid, nil},
		{"empty application", actionsAppBuild, `<manifest><application /></manifest>`, valid, nil},
		{"no manifest", actionsAppBuild, "", valid, nil},
		{"other problems", actionsAppBuild, actionsManifest, "<actions>\n    <action />\n</actions>\n",
			[]string{"actions.xml:2:5: Missing required attribute `intentName`"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			files := map[string]string{"build.gradle.kts": test.build, "src/main/res/xml/actions.xml": test.actions}
			if test.manifest != "" {
				files["src/main/AndroidManifest.xml"] = test.manifest
			}
			if got := actionsXMLFindings(t, files); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("findings:\n%s\nwant:\n%s", lines(got), lines(test.want))
			}
		})
	}
}
