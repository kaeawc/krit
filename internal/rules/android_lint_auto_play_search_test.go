package rules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/android"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

const (
	autoTestManifest = `<manifest xmlns:android="http://schemas.android.com/apk/res/android">
    <application>
        <meta-data android:name="com.google.android.gms.car.application" android:resource="@xml/automotive_app_desc" />
    </application>
</manifest>
`
	autoTestDescriptor = "<automotiveApp>\n    <uses name=\"media\" />\n</automotiveApp>\n"
	autoKotlinHeader   = "package com.example\n\nimport android.os.Bundle\nimport android.support.v4.media.session.MediaSessionCompat\n\n"
	autoJavaHeader     = "package com.example;\n\nimport android.os.Bundle;\nimport android.media.session.MediaSession;\n\n"
)

type autoModule struct {
	manifest, descriptor, descriptorPath string
}

func defaultAutoModule() autoModule {
	return autoModule{manifest: autoTestManifest, descriptor: autoTestDescriptor, descriptorPath: "xml/automotive_app_desc.xml"}
}

// runMissingOnPlayFromSearch runs the rule on source files of an app module laid out as m describes. Each source is
// keyed by its path under src/.
func runMissingOnPlayFromSearch(t *testing.T, m autoModule, sources map[string]string) []scanner.Finding {
	t.Helper()
	dir := t.TempDir()
	main := filepath.Join(dir, "app", "src", "main")
	res := filepath.Join(main, "res")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if m.manifest != "" {
		write(filepath.Join(main, "AndroidManifest.xml"), m.manifest)
	}
	if m.descriptor != "" {
		write(filepath.Join(res, m.descriptorPath), m.descriptor)
	} else if err := os.MkdirAll(res, 0o755); err != nil {
		t.Fatal(err)
	}
	var files []*scanner.File
	for rel, src := range sources {
		path := filepath.Join(dir, "app", "src", rel)
		if strings.HasSuffix(rel, ".java") {
			files = append(files, writeAndParseJava(t, filepath.Dir(path), filepath.Base(path), src))
		} else {
			files = append(files, writeAndParse(t, filepath.Dir(path), filepath.Base(path), src))
		}
	}
	for _, r := range api.Registry {
		if r.ID != "MissingOnPlayFromSearch" {
			continue
		}
		idx := &android.ResourceIndex{ResDirs: []string{res}}
		if reader, ok := r.Implementation.(ResourceSourceReader); !ok {
			t.Fatal("MissingOnPlayFromSearch does not implement ResourceSourceReader")
		} else if got := reader.ReadsSourcesFor(idx); got != autoMediaAppResDir(res) {
			t.Fatalf("ReadsSourcesFor = %v, gate = %v", got, !got)
		}
		ctx := &api.Context{
			ParsedFiles:   files,
			ResourceIndex: idx,
			Collector:     scanner.NewFindingCollector(0),
			Rule:          r,
		}
		r.Check(ctx)
		return ctx.Collector.Columns().Findings()
	}
	t.Fatal("MissingOnPlayFromSearch rule not found")
	return nil
}

func TestMissingOnPlayFromSearchSources(t *testing.T) {
	cases := []struct {
		name, file, src string
		want            int
	}{
		{"kotlin compat callback", "A.kt", autoKotlinHeader + "class A : MediaSessionCompat.Callback()\n", 1},
		{"kotlin implements search", "A.kt", autoKotlinHeader +
			"class A : MediaSessionCompat.Callback() {\n    override fun onPlayFromSearch(query: String?, extras: Bundle?) {}\n}\n", 0},
		{"kotlin qualified parameter types", "A.kt", autoKotlinHeader +
			"class A : MediaSessionCompat.Callback() {\n    override fun onPlayFromSearch(query: kotlin.String, extras: android.os.Bundle?) {}\n}\n", 0},
		{"kotlin wrong parameter types", "A.kt", autoKotlinHeader +
			"class A : MediaSessionCompat.Callback() {\n    fun onPlayFromSearch(query: String, extras: Int) {}\n}\n", 1},
		{"kotlin method of a nested class counts", "A.kt", autoKotlinHeader +
			"class A : MediaSessionCompat.Callback() {\n    class Inner {\n        fun onPlayFromSearch(q: String, b: Bundle) {}\n    }\n}\n", 0},
		{"kotlin abstract", "A.kt", autoKotlinHeader + "abstract class A : MediaSessionCompat.Callback()\n", 0},
		{"kotlin sealed", "A.kt", autoKotlinHeader + "sealed class A : MediaSessionCompat.Callback()\n", 0},
		{"kotlin open is checked", "A.kt", autoKotlinHeader + "open class A : MediaSessionCompat.Callback()\n", 1},
		{"kotlin object", "A.kt", autoKotlinHeader + "object A : MediaSessionCompat.Callback()\n", 1},
		{"kotlin object expression", "A.kt", autoKotlinHeader +
			"val callback = object : MediaSessionCompat.Callback() {\n    override fun onPlay() {}\n}\n", 1},
		{"kotlin platform callback, nested import", "A.kt",
			"package com.example\n\nimport android.media.session.MediaSession.Callback\n\nclass A : Callback()\n", 1},
		{"kotlin wildcard import", "A.kt",
			"package com.example\n\nimport android.support.v4.media.session.*\n\nclass A : MediaSessionCompat.Callback()\n", 1},
		{"kotlin fully qualified", "A.kt",
			"package com.example\n\nclass A : android.media.session.MediaSession.Callback()\n", 1},
		{"kotlin through a project class", "A.kt", autoKotlinHeader +
			"abstract class Base : MediaSessionCompat.Callback()\n\nclass A : Base()\n", 1},
		{"kotlin local lookalike", "A.kt",
			"package com.example\n\nopen class Callback\n\nclass A : Callback()\n", 0},
		{"kotlin other library Callback", "A.kt",
			"package com.example\n\nimport androidx.media2.session.MediaSession\n\nclass A : MediaSession.SessionCallback()\n", 0},
		{"java platform callback", "A.java", autoJavaHeader + "public class A extends MediaSession.Callback {\n}\n", 1},
		{"java implements search", "A.java", autoJavaHeader +
			"public class A extends MediaSession.Callback {\n    @Override\n    public void onPlayFromSearch(String query, Bundle extras) {}\n}\n", 0},
		{"java qualified parameter types", "A.java", autoJavaHeader +
			"public class A extends MediaSession.Callback {\n    public void onPlayFromSearch(final java.lang.String q, @Nullable android.os.Bundle b) {}\n}\n", 0},
		{"java abstract", "A.java", autoJavaHeader + "public abstract class A extends MediaSession.Callback {\n}\n", 0},
		{"java anonymous class", "A.java", autoJavaHeader +
			"class A {\n    Object c = new MediaSession.Callback() {\n        public void onPlay() {}\n    };\n}\n", 1},
		{"java local lookalike", "A.java",
			"package com.example;\n\nclass Callback {}\n\nclass A extends Callback {}\n", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runMissingOnPlayFromSearch(t, defaultAutoModule(), map[string]string{"main/java/com/example/" + tc.file: tc.src})
			if len(got) != tc.want {
				t.Fatalf("got %d findings, want %d: %+v", len(got), tc.want, got)
			}
			for _, f := range got {
				if f.Message != missingOnPlayFromSearchMessage {
					t.Fatalf("message = %q", f.Message)
				}
			}
		})
	}
}

func TestMissingOnPlayFromSearchReportsAtClassName(t *testing.T) {
	got := runMissingOnPlayFromSearch(t, defaultAutoModule(), map[string]string{
		"main/java/com/example/MSessionCallback.java": "package com.example;\n\nimport android.media.session.MediaSession.Callback;\n\n" +
			"public class MSessionCallback extends Callback {\n}\n",
	})
	if len(got) != 1 || got[0].Line != 5 || got[0].Col != 14 {
		t.Fatalf("want one finding at 5:14 (Lint's location), got %+v", got)
	}
}

func TestMissingOnPlayFromSearchMediaAppGate(t *testing.T) {
	src := map[string]string{"main/java/com/example/A.kt": autoKotlinHeader + "class A : MediaSessionCompat.Callback()\n"}
	cases := []struct {
		name string
		m    autoModule
		want int
	}{
		{"media app", defaultAutoModule(), 1},
		{"descriptor in a qualified xml folder", autoModule{autoTestManifest, autoTestDescriptor, "xml-v21/automotive_app_desc.xml"}, 1},
		{"no manifest", autoModule{"", autoTestDescriptor, "xml/automotive_app_desc.xml"}, 0},
		{"no meta-data", autoModule{"<manifest xmlns:android=\"http://schemas.android.com/apk/res/android\"><application /></manifest>",
			autoTestDescriptor, "xml/automotive_app_desc.xml"}, 0},
		{"meta-data names another file", autoModule{autoTestManifest, autoTestDescriptor, "xml/other_desc.xml"}, 0},
		{"meta-data is not an xml resource", autoModule{strings.Replace(autoTestManifest, "@xml/", "@raw/", 1),
			autoTestDescriptor, "xml/automotive_app_desc.xml"}, 0},
		{"notification app", autoModule{autoTestManifest, strings.Replace(autoTestDescriptor, "media", "notification", 1),
			"xml/automotive_app_desc.xml"}, 0},
		{"media among other uses", autoModule{autoTestManifest,
			"<automotiveApp>\n    <uses name=\"notification\" />\n    <uses name=\"media\" />\n</automotiveApp>\n",
			"xml/automotive_app_desc.xml"}, 1},
		{"no descriptor", autoModule{autoTestManifest, "", ""}, 0},
		{"only the first car meta-data counts", autoModule{strings.Replace(autoTestManifest, "<application>",
			"<application>\n        <meta-data android:name=\"com.google.android.gms.car.application\" android:resource=\"@xml/other_desc\" />", 1),
			autoTestDescriptor, "xml/automotive_app_desc.xml"}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := runMissingOnPlayFromSearch(t, tc.m, src); len(got) != tc.want {
				t.Fatalf("got %d findings, want %d: %+v", len(got), tc.want, got)
			}
		})
	}
}

func TestMissingOnPlayFromSearchSkipsTestSourcesAndOtherModules(t *testing.T) {
	cb := autoKotlinHeader + "class A : MediaSessionCompat.Callback()\n"
	got := runMissingOnPlayFromSearch(t, defaultAutoModule(), map[string]string{
		"test/java/com/example/A.kt":               cb,
		"../../lib/src/main/java/com/example/A.kt": cb,
	})
	if len(got) != 0 {
		t.Fatalf("want no findings for test sources or another module, got %+v", got)
	}
}
