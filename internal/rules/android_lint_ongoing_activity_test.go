package rules

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/android"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

const ongoingRedVector = `<vector xmlns:android="http://schemas.android.com/apk/res/android"
    android:width="24dp" android:height="24dp" android:viewportWidth="24" android:viewportHeight="24">
    <path android:fillColor="#FF0000" android:pathData="M0,0h4v4h-4z" />
</vector>
`

// runActivityIconColor runs the rule on one source file of a module whose drawable folder holds ic.xml (a red vector).
func runActivityIconColor(t *testing.T, name, src string) []scanner.Finding {
	t.Helper()
	dir := t.TempDir()
	res := filepath.Join(dir, "app", "src", "main", "res")
	if err := os.MkdirAll(filepath.Join(res, "drawable"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(res, "drawable", "ic.xml"), []byte(ongoingRedVector), 0o644); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(dir, "app", "src", "main", "java", "com", "example")
	var file *scanner.File
	if strings.HasSuffix(name, ".java") {
		file = writeAndParseJava(t, srcDir, name, src)
	} else {
		file = writeAndParse(t, srcDir, name, src)
	}
	for _, r := range api.Registry {
		if r.ID != "ActivityIconColor" {
			continue
		}
		ctx := &api.Context{
			ParsedFiles:   []*scanner.File{file},
			ResourceIndex: &android.ResourceIndex{ResDirs: []string{res}},
			Collector:     scanner.NewFindingCollector(0),
			Rule:          r,
		}
		r.Check(ctx)
		return ctx.Collector.Columns().Findings()
	}
	t.Fatal("ActivityIconColor rule not found")
	return nil
}

func TestActivityIconColorReceiverProof(t *testing.T) {
	const kotlinHeader = "package com.example\n\nimport androidx.wear.ongoing.OngoingActivity\n\n"
	cases := []struct {
		name, file, src string
		want            int
	}{
		{"chained constructor", "A.kt", kotlinHeader +
			"fun f(c: Context) { OngoingActivity.Builder(c, 1, b).setStaticIcon(R.drawable.ic).build() }\n", 1},
		{"builder methods before the setter", "A.kt", kotlinHeader +
			"fun f(c: Context) { OngoingActivity.Builder(c, 1, b).setTouchIntent(p).setAnimatedIcon(R.drawable.ic) }\n", 1},
		{"variable initialized as builder", "A.kt", kotlinHeader +
			"fun f(c: Context) {\n    val o = OngoingActivity.Builder(c, 1, b)\n    o.setStaticIcon(R.drawable.ic)\n}\n", 1},
		{"parameter declared as builder", "A.kt", kotlinHeader +
			"fun f(o: OngoingActivity.Builder) { o.setStaticIcon(R.drawable.ic) }\n", 1},
		{"apply lambda", "A.kt", kotlinHeader +
			"fun f(c: Context) { OngoingActivity.Builder(c, 1, b).apply { setStaticIcon(R.drawable.ic) } }\n", 1},
		{"with lambda and this", "A.kt", kotlinHeader +
			"fun f(o: OngoingActivity.Builder) { with(o) { this.setStaticIcon(R.drawable.ic) } }\n", 1},
		{"nested builder import", "A.kt", "package com.example\n\nimport androidx.wear.ongoing.OngoingActivity.Builder\n\n" +
			"fun f(c: Context) { Builder(c, 1, b).setStaticIcon(R.drawable.ic) }\n", 1},
		{"star import", "A.kt", "package com.example\n\nimport androidx.wear.ongoing.*\n\n" +
			"fun f(c: Context) { OngoingActivity.Builder(c, 1, b).setStaticIcon(R.drawable.ic) }\n", 1},
		{"qualified R class", "A.kt", kotlinHeader +
			"fun f(c: Context) { OngoingActivity.Builder(c, 1, b).setStaticIcon(com.example.R.drawable.ic) }\n", 1},
		{"name matched whatever the resource type", "A.kt", kotlinHeader +
			"fun f(c: Context) { OngoingActivity.Builder(c, 1, b).setStaticIcon(R.mipmap.ic) }\n", 1},
		{"java chain", "A.java", "package com.example;\n\nimport androidx.wear.ongoing.OngoingActivity;\n\n" +
			"class A { void f() { new OngoingActivity.Builder(c, 1, b).setStaticIcon(R.drawable.ic); } }\n", 1},
		{"java local", "A.java", "package com.example;\n\nimport androidx.wear.ongoing.OngoingActivity;\n\n" +
			"class A { void f() { OngoingActivity.Builder o = new OngoingActivity.Builder(c, 1, b); o.setAnimatedIcon(R.drawable.ic); } }\n", 1},

		{"other Builder class", "A.kt", "package com.example\n\nimport androidx.core.app.NotificationCompat\n" +
			"import androidx.wear.ongoing.OngoingActivity\n\n" +
			"fun f(c: Context) { NotificationCompat.Builder(c, \"x\").setStaticIcon(R.drawable.ic) }\n", 0},
		{"local Builder lookalike", "A.kt", kotlinHeader + "class Builder { fun setStaticIcon(i: Int) = this }\n" +
			"fun f() { Builder().setStaticIcon(R.drawable.ic) }\n", 0},
		{"OngoingActivity from another package", "A.kt", "package com.example\n\nimport com.other.OngoingActivity\n\n" +
			"fun f(c: Context) { OngoingActivity.Builder(c, 1, b).setStaticIcon(R.drawable.ic) }\n", 0},
		{"unknown receiver", "A.kt", kotlinHeader + "fun f(o: Any) { o.setStaticIcon(R.drawable.ic) }\n", 0},
		{"unqualified call outside a builder lambda", "A.kt", kotlinHeader +
			"fun setStaticIcon(i: Int) {}\nfun f() { setStaticIcon(R.drawable.ic) }\n", 0},
		{"apply on another receiver", "A.kt", kotlinHeader +
			"fun f(o: Other) { o.apply { setStaticIcon(R.drawable.ic) } }\n", 0},
		{"icon object instead of a resource", "A.kt", kotlinHeader +
			"fun f(c: Context, i: Icon) { OngoingActivity.Builder(c, 1, b).setStaticIcon(i) }\n", 0},
		{"resource id in a variable", "A.kt", kotlinHeader +
			"fun f(c: Context) {\n    val id = R.drawable.ic\n    OngoingActivity.Builder(c, 1, b).setStaticIcon(id)\n}\n", 0},
		{"other resource name", "A.kt", kotlinHeader +
			"fun f(c: Context) { OngoingActivity.Builder(c, 1, b).setStaticIcon(R.drawable.other) }\n", 0},
		{"comment mentions the call", "A.kt", kotlinHeader +
			"// OngoingActivity.Builder(c, 1, b).setStaticIcon(R.drawable.ic)\nfun f() {}\n", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runActivityIconColor(t, tc.file, tc.src)
			if len(got) != tc.want {
				t.Fatalf("got %d findings, want %d: %+v", len(got), tc.want, got)
			}
			for _, f := range got {
				if filepath.Base(f.File) != "ic.xml" || f.Line != 3 || f.Col != 30 {
					t.Errorf("finding at %s:%d:%d, want ic.xml:3:30 (the fillColor value)", filepath.Base(f.File), f.Line, f.Col)
				}
				if !strings.HasSuffix(f.Message, "icon for an ongoing activity should be white with a transparent background") {
					t.Errorf("message %q", f.Message)
				}
			}
		})
	}
}

func TestActivityIconColorMessageNamesTheSetter(t *testing.T) {
	src := "package com.example\n\nimport androidx.wear.ongoing.OngoingActivity\n\n" +
		"fun f(c: Context) { OngoingActivity.Builder(c, 1, b).setAnimatedIcon(R.drawable.ic) }\n"
	got := runActivityIconColor(t, "A.kt", src)
	if len(got) != 1 || got[0].Message != "The animated icon for an ongoing activity should be white with a transparent background" {
		t.Fatalf("got %+v", got)
	}
	// The last call for a resource name wins, as in the detector's map.
	src = "package com.example\n\nimport androidx.wear.ongoing.OngoingActivity\n\n" +
		"fun f(c: Context) {\n    OngoingActivity.Builder(c, 1, b).setAnimatedIcon(R.drawable.ic)\n" +
		"    OngoingActivity.Builder(c, 2, b).setStaticIcon(R.drawable.ic)\n}\n"
	got = runActivityIconColor(t, "A.kt", src)
	if len(got) != 1 || got[0].Message != "The static icon for an ongoing activity should be white with a transparent background" {
		t.Fatalf("got %+v", got)
	}
}

func TestOngoingIsRGBColor(t *testing.T) {
	for v, want := range map[string]bool{
		"#ff0000": true, "#a1b2c3": true, "#ff000000": false, "#f00": false, "@color/red": false,
		"?attr/colorPrimary": false, "#gg0000": false, "ff0000": false,
	} {
		if got := ongoingIsRGBColor(v); got != want {
			t.Errorf("ongoingIsRGBColor(%q) = %v, want %v", v, got, want)
		}
	}
}

// IconDetector.isWhite accepts transparent and white pixels, and gray pixels that differ from a neighbor (anti-aliasing
// edges); a colored pixel or a gray pixel inside a flat gray area fails it.
func TestOngoingImageIsWhite(t *testing.T) {
	newImg := func(fill func(img *image.NRGBA)) image.Image {
		img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
		fill(img)
		return img
	}
	white := color.NRGBA{255, 255, 255, 255}
	cases := []struct {
		name string
		img  image.Image
		want bool
	}{
		{"transparent", newImg(func(*image.NRGBA) {}), true},
		{"white square", newImg(func(img *image.NRGBA) { img.SetNRGBA(1, 1, white); img.SetNRGBA(2, 1, white) }), true},
		{"translucent white", newImg(func(img *image.NRGBA) { img.SetNRGBA(1, 1, color.NRGBA{255, 255, 255, 40}) }), true},
		{"gray edge next to white", newImg(func(img *image.NRGBA) {
			img.SetNRGBA(1, 1, white)
			img.SetNRGBA(2, 1, color.NRGBA{128, 128, 128, 255})
		}), true},
		{"red pixel", newImg(func(img *image.NRGBA) { img.SetNRGBA(1, 1, color.NRGBA{255, 0, 0, 255}) }), false},
		{"flat gray", newImg(func(img *image.NRGBA) {
			for y := 0; y < 4; y++ {
				for x := 0; x < 4; x++ {
					img.SetNRGBA(x, y, color.NRGBA{90, 90, 90, 255})
				}
			}
		}), false},
		{"opaque black background", image.NewGray(image.Rect(0, 0, 3, 3)), false},
	}
	for _, tc := range cases {
		if got := ongoingImageIsWhite(tc.img); got != tc.want {
			t.Errorf("%s: ongoingImageIsWhite = %v, want %v", tc.name, got, tc.want)
		}
	}
}
