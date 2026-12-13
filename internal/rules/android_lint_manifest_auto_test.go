package rules_test

import (
	"reflect"
	"strings"
	"testing"
)

const autoMediaDescriptor = `<?xml version="1.0" encoding="utf-8"?>
<automotiveApp>
    <uses name="media"/>
</automotiveApp>
`

// autoManifest is the manifest of Lint's AndroidAutoDetectorTest.testMissingMediaSearchIntent, with `extra` placed
// inside the service after its MediaBrowserService filter and `resource` as the car-application meta-data resource.
func autoManifest(resource, extra string) string {
	return `<?xml version="1.0" encoding="utf-8"?>
<manifest xmlns:android="http://schemas.android.com/apk/res/android"
          xmlns:tools="http://schemas.android.com/tools"
          package="com.example.android.uamp">

    <application
        android:name=".UAMPApplication"
        android:label="@string/app_name"
        android:theme="@style/UAmpAppTheme">

    <meta-data
        android:name="com.google.android.gms.car.application"
        android:resource="` + resource + `"/>

        <service
            android:name=".MusicService"
            android:exported="true"
            tools:ignore="ExportedService">
            <intent-filter>
                <action android:name="android.media.browse.MediaBrowserService"/>
            </intent-filter>
` + extra + `
        </service>

    </application>

</manifest>
`
}

const mediaSearchFilter = `            <intent-filter>
                <action android:name="android.media.action.MEDIA_PLAY_FROM_SEARCH"/>
                <category android:name="android.intent.category.DEFAULT"/>
            </intent-filter>`

// Expected positions come from Lint's AndroidAutoDetectorTest: testMissingMediaSearchIntent reports
// AndroidManifest.xml:6 at the `<application` start tag, and the manifest with the search filter is clean.
func TestMissingIntentFilterForMediaSearchLintParity(t *testing.T) {
	const rule = "MissingIntentFilterForMediaSearch"
	cases := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{
			name: "missing search filter",
			files: map[string]string{
				"AndroidManifest.xml":             autoManifest("@xml/automotive_app_desc", ""),
				"res/xml/automotive_app_desc.xml": autoMediaDescriptor,
			},
			want: []string{"AndroidManifest.xml:6:5"},
		},
		{
			name: "descriptor in a qualified xml folder",
			files: map[string]string{
				"AndroidManifest.xml":                 autoManifest("@xml/automotive_app_desc", ""),
				"res/xml-v21/automotive_app_desc.xml": autoMediaDescriptor,
			},
			want: []string{"AndroidManifest.xml:6:5"},
		},
		{
			name: "action outside an intent-filter does not count",
			files: map[string]string{
				"AndroidManifest.xml": autoManifest("@xml/automotive_app_desc",
					`            <action android:name="android.media.action.MEDIA_PLAY_FROM_SEARCH"/>`),
				"res/xml/automotive_app_desc.xml": autoMediaDescriptor,
			},
			want: []string{"AndroidManifest.xml:6:5"},
		},
		{
			name: "search filter on the service",
			files: map[string]string{
				"AndroidManifest.xml":             autoManifest("@xml/automotive_app_desc", mediaSearchFilter),
				"res/xml/automotive_app_desc.xml": autoMediaDescriptor,
			},
		},
		{
			name: "search filter on another component",
			files: map[string]string{
				"AndroidManifest.xml": strings.Replace(autoManifest("@xml/automotive_app_desc", ""), "    </application>",
					"        <activity android:name=\".Search\" android:exported=\"true\">\n"+mediaSearchFilter+"\n        </activity>\n    </application>", 1),
				"res/xml/automotive_app_desc.xml": autoMediaDescriptor,
			},
		},
		{
			name: "descriptor without media",
			files: map[string]string{
				"AndroidManifest.xml": autoManifest("@xml/automotive_app_desc", ""),
				"res/xml/automotive_app_desc.xml": `<automotiveApp>
    <uses name="sms"/>
    <uses name="notification"/>
</automotiveApp>
`,
			},
		},
		{
			name: "media uses nested below automotiveApp's children",
			files: map[string]string{
				"AndroidManifest.xml": autoManifest("@xml/automotive_app_desc", ""),
				"res/xml/automotive_app_desc.xml": `<automotiveApp>
    <group><uses name="media"/></group>
</automotiveApp>
`,
			},
		},
		{
			name: "media descriptor the meta-data does not name",
			files: map[string]string{
				"AndroidManifest.xml":             autoManifest("@xml/other_desc", ""),
				"res/xml/automotive_app_desc.xml": autoMediaDescriptor,
				"res/xml/other_desc.xml":          "<automotiveApp>\n    <uses name=\"template\"/>\n</automotiveApp>\n",
			},
		},
		{
			name: "meta-data resource is not an xml resource",
			files: map[string]string{
				"AndroidManifest.xml":             autoManifest("@raw/automotive_app_desc", ""),
				"res/xml/automotive_app_desc.xml": autoMediaDescriptor,
			},
		},
		{
			name: "no car application meta-data",
			files: map[string]string{
				"AndroidManifest.xml": strings.Replace(autoManifest("@xml/automotive_app_desc", ""),
					"com.google.android.gms.car.application", "com.example.other", 1),
				"res/xml/automotive_app_desc.xml": autoMediaDescriptor,
			},
		},
		{
			name: "descriptor missing",
			files: map[string]string{
				"AndroidManifest.xml": autoManifest("@xml/automotive_app_desc", ""),
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := projectManifestFindings(t, rule, c.files); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("positions:\n got  %v\n want %v", got, c.want)
			}
		})
	}
}
