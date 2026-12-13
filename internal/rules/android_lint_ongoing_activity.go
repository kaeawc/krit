package rules

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// Port of Android Lint 32.4.1's ActivityIconColorDetector (ActivityIconColor).
//
// The detector collects the resources passed to androidx.wear.ongoing.OngoingActivity.Builder's setAnimatedIcon and
// setStaticIcon, keyed by resource name (the last call for a name wins). In a second pass it reads the drawable and
// mipmap folders: a fillColor, strokeColor or color attribute of an XML file with that name whose value is a #rrggbb
// color other than black or white is reported at the value, and a bitmap with that name that IconDetector.isWhite
// rejects is reported at the call's argument.

const (
	ongoingActivityBuilderFQN = "androidx.wear.ongoing.OngoingActivity.Builder"
	ongoingIconMessageSuffix  = " for an ongoing activity should be white with a transparent background"
)

// ActivityIconColorRule mirrors Lint's ActivityIconColor: an ongoing activity icon that is not white.
type ActivityIconColorRule struct {
	AndroidRule
}

// Confidence reports a high base confidence: the builder must be proven from source and the resources are read as
// Lint reads them.
func (r *ActivityIconColorRule) Confidence() float64 { return api.ConfidenceHigh }

// AndroidDependencies reports no indexed resource data: the rule reads the drawable and mipmap folders itself.
func (r *ActivityIconColorRule) AndroidDependencies() AndroidDataDependency { return AndroidDepNone }

// ongoingIconSetterNames are the OngoingActivity.Builder methods the detector visits.
var ongoingIconSetterNames = map[string]bool{"setAnimatedIcon": true, "setStaticIcon": true}

// ongoingBuilderMethods are the OngoingActivity.Builder methods that return the builder, so a chain of them keeps the
// builder type.
var ongoingBuilderMethods = map[string]bool{
	"setAnimatedIcon": true, "setStaticIcon": true, "setTouchIntent": true, "setLocusId": true,
	"setOngoingActivityId": true, "setStatus": true, "setCategory": true, "setTitle": true,
	// Kotlin's apply and also return their receiver.
	"apply": true, "also": true,
}

// ongoingIconCall is the detector's IconSetterInfo: where the argument is and what the finding says.
type ongoingIconCall struct {
	file    *scanner.File
	arg     uint32
	message string
}

func (r *ActivityIconColorRule) check(ctx *api.Context) {
	idx := ctx.ResourceIndex
	if idx == nil || len(idx.ResDirs) == 0 || len(ctx.ParsedFiles) == 0 {
		return
	}
	module := ""
	if ctx.File != nil {
		module = onClickModuleDir(ctx, ctx.File.Path)
	}
	calls := ongoingIconCalls(ctx, module)
	if len(calls) == 0 {
		return
	}
	for _, resDir := range idx.ResDirs {
		for _, path := range ongoingIconFolderFiles(resDir) {
			name := filepath.Base(path)
			if strings.HasSuffix(name, ".xml") {
				call, ok := calls[strings.TrimSuffix(name, ".xml")]
				if ok {
					ongoingCheckXMLIcon(ctx, path, call.message)
				}
				continue
			}
			if strings.HasSuffix(name, ".json") {
				continue
			}
			// substringBeforeLast("."): foo.9.png is "foo.9", which no R.drawable name matches.
			key := name
			if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
				key = name[:dot]
			}
			call, ok := calls[key]
			if !ok {
				continue
			}
			if white, ok := ongoingBitmapIsWhite(path); ok && !white {
				ctx.Emit(lintFindingAtNodeIn(call.file, call.arg, call.message))
			}
		}
	}
}

// ongoingIconCalls collects the icon setter calls of the module's non-test sources, keyed by resource name. Files are
// visited in path order and calls in source order, and a later call for a name replaces an earlier one, as the
// detector's map does.
func ongoingIconCalls(ctx *api.Context, module string) map[string]ongoingIconCall {
	files := make([]*scanner.File, 0, len(ctx.ParsedFiles))
	for _, file := range ctx.ParsedFiles {
		if file == nil || file.FlatTree == nil || isProjectTestFile(ctx, file.Path) {
			continue
		}
		if file.Language != scanner.LangKotlin && file.Language != scanner.LangJava {
			continue
		}
		if !bytes.Contains(file.Content, []byte("OngoingActivity")) ||
			(!bytes.Contains(file.Content, []byte("setAnimatedIcon")) && !bytes.Contains(file.Content, []byte("setStaticIcon"))) {
			continue
		}
		if module != "" && !onClickSameModule(ctx, file.Path, module) {
			continue
		}
		files = append(files, file)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	out := map[string]ongoingIconCall{}
	for _, file := range files {
		var nodes []uint32
		for _, t := range []string{"call_expression", "method_invocation"} {
			file.FlatWalkNodes(0, t, func(n uint32) { nodes = append(nodes, n) })
		}
		sort.Slice(nodes, func(i, j int) bool { return file.FlatStartByte(nodes[i]) < file.FlatStartByte(nodes[j]) })
		for _, n := range nodes {
			call, ok := lintCallAt(file, n)
			if !ok || !ongoingIconSetterNames[call.Name] || len(call.Args) == 0 || call.Args[0] == 0 {
				continue
			}
			name, ok := ongoingResourceName(file, call.Args[0])
			if !ok || !ongoingCallOnBuilder(file, call) {
				continue
			}
			kind := "static icon"
			if call.Name == "setAnimatedIcon" {
				kind = "animated icon"
			}
			out[name] = ongoingIconCall{file: file, arg: call.Args[0], message: "The " + kind + ongoingIconMessageSuffix}
		}
	}
	return out
}

// ongoingResourceName returns the resource name of an `R.<type>.<name>` reference (optionally package-qualified, as
// `android.R.drawable.x` or `com.example.R.mipmap.x`), which is what ResourceEvaluator.getResource resolves. The
// detector keys on the name alone, whatever the resource type.
func ongoingResourceName(file *scanner.File, arg uint32) (string, bool) {
	for file.FlatType(arg) == "parenthesized_expression" {
		arg = file.FlatNamedChild(arg, 0)
	}
	switch file.FlatType(arg) {
	case "navigation_expression", "field_access":
	default:
		return "", false
	}
	parts := strings.Split(strings.Join(strings.Fields(file.FlatNodeText(arg)), ""), ".")
	if len(parts) < 3 || parts[len(parts)-3] != "R" {
		return "", false
	}
	for _, p := range parts {
		if !lintIdentOnly(p) {
			return "", false
		}
	}
	return parts[len(parts)-1], true
}

// ongoingCallOnBuilder reports whether the setter's receiver is proven to be an OngoingActivity.Builder: a builder
// constructor, a chain of builder methods on one, a variable declared or initialized as one, or the receiver of an
// apply, run or with lambda that encloses an unqualified call.
func ongoingCallOnBuilder(file *scanner.File, call lintCall) bool {
	recv := strings.TrimSpace(call.ReceiverText)
	if call.ReceiverNode == 0 || recv == "this" {
		return ongoingImplicitBuilder(file, call.Idx)
	}
	return ongoingIsBuilderExpr(file, call.ReceiverNode, 0)
}

// ongoingImplicitBuilder resolves an implicit receiver: the nearest enclosing apply, run or with lambda decides. A
// function, class or object boundary ends the search, since a builder there would need a declared receiver.
func ongoingImplicitBuilder(file *scanner.File, idx uint32) bool {
	for cur, ok := file.FlatParent(idx); ok; cur, ok = file.FlatParent(cur) {
		switch file.FlatType(cur) {
		case "lambda_literal":
			if recv, ok := tileReceiverLambdaReceiver(file, cur); ok {
				return recv != 0 && ongoingIsBuilderExpr(file, recv, 0)
			}
		case "function_declaration", "method_declaration", "class_declaration", "object_declaration",
			"object_literal", "class_body", "anonymous_function":
			return false
		}
	}
	return false
}

// ongoingIsBuilderExpr reports an expression proven to be an OngoingActivity.Builder.
func ongoingIsBuilderExpr(file *scanner.File, expr uint32, depth int) bool {
	if expr == 0 || depth > 8 {
		return false
	}
	switch file.FlatType(expr) {
	case "parenthesized_expression":
		return ongoingIsBuilderExpr(file, file.FlatNamedChild(expr, 0), depth+1)
	case "simple_identifier", "identifier":
		name := file.FlatNodeText(expr)
		if typ, init, found := tileNearestDeclaration(file, expr, name); found {
			if typ != "" {
				return lintTypeRefMatches(file, lintTrimGenerics(strings.TrimSuffix(typ, "?")), ongoingActivityBuilderFQN)
			}
			return init != 0 && ongoingIsBuilderExpr(file, init, depth+1)
		}
		typ := lintDeclaredTypeText(file, expr, name)
		return lintTypeRefMatches(file, lintTrimGenerics(strings.TrimSuffix(typ, "?")), ongoingActivityBuilderFQN)
	case "call_expression", "method_invocation", "object_creation_expression":
		c, ok := lintCallAt(file, expr)
		if !ok {
			return false
		}
		if file.FlatType(expr) == "object_creation_expression" || c.Name == "Builder" {
			return lintTypeRefMatches(file, lintTrimGenerics(c.TypeText), ongoingActivityBuilderFQN)
		}
		if ongoingBuilderMethods[c.Name] && c.ReceiverNode != 0 {
			return ongoingIsBuilderExpr(file, c.ReceiverNode, depth+1)
		}
	}
	return false
}

// ongoingIconFolderFiles lists the regular files of the drawable and mipmap folders of resDir (qualifiers included),
// the folders the detector's appliesTo accepts, in path order.
func ongoingIconFolderFiles(resDir string) []string {
	folders, err := os.ReadDir(resDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, folder := range folders {
		name := folder.Name()
		if !folder.IsDir() || !ongoingIsIconFolder(name) {
			continue
		}
		files, err := os.ReadDir(filepath.Join(resDir, name))
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.Type().IsRegular() {
				out = append(out, filepath.Join(resDir, name, f.Name()))
			}
		}
	}
	sort.Strings(out)
	return out
}

func ongoingIsIconFolder(name string) bool {
	for _, kind := range []string{"drawable", "mipmap"} {
		if name == kind || strings.HasPrefix(name, kind+"-") {
			return true
		}
	}
	return false
}

// ongoingColorAttrs are the attribute local names the detector visits, in any namespace.
var ongoingColorAttrs = map[string]bool{"fillColor": true, "strokeColor": true, "color": true}

// ongoingCheckXMLIcon reports each fillColor, strokeColor or color attribute whose lower-cased value is exactly a
// #rrggbb color other than #000000 and #ffffff. An #aarrggbb value, a theme or resource reference and a short #rgb
// color are not checked, as in Lint.
func ongoingCheckXMLIcon(ctx *api.Context, path, message string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	root, err := android.ParseXMLAST(context.Background(), data)
	if err != nil || root == nil {
		return
	}
	doc := &resXMLDoc{path: path, data: data, root: root, lineStarts: resLineStarts(data)}
	var walk func(n *android.XMLNode)
	walk = func(n *android.XMLNode) {
		for _, a := range n.Attrs {
			local := a.Name
			if i := strings.LastIndexByte(local, ':'); i >= 0 {
				local = local[i+1:]
			}
			if strings.HasPrefix(a.Name, "xmlns") || !ongoingColorAttrs[local] {
				continue
			}
			if v := strings.ToLower(a.Value); ongoingIsRGBColor(v) && v != "#000000" && v != "#ffffff" {
				ctx.Emit(doc.finding(doc.valueOffset(a), message))
			}
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
}

// ongoingIsRGBColor matches the detector's #[a-fA-F\d]{6} over the whole value.
func ongoingIsRGBColor(v string) bool {
	if len(v) != 7 || v[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := v[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// ongoingBitmapIsWhite decodes a PNG, JPEG or GIF and applies IconDetector.isWhite. ok is false for a format whose
// javax.imageio result krit cannot reproduce (WebP has no reader on Lint's classpath, so the detector fails on it)
// and for a file that does not decode.
func ongoingBitmapIsWhite(path string) (white, ok bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif":
	default:
		return false, false
	}
	f, err := os.Open(path)
	if err != nil {
		return false, false
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return false, false
	}
	return ongoingImageIsWhite(img), true
}

// ongoingImageIsWhite is IconDetector.isWhite over BufferedImage.getRGB's non-premultiplied ARGB: every pixel is
// transparent, white, or a gray anti-aliasing pixel that differs from one of its four neighbors. Any other pixel, a
// colored one or a gray one inside a flat area, makes the image not white.
func ongoingImageIsWhite(img image.Image) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	argb := func(x, y int) uint32 {
		c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
		return uint32(c.A)<<24 | uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B)
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			rgb := argb(x, y)
			if rgb&0xff000000 == 0 || rgb&0xffffff == 0xffffff {
				continue
			}
			r, g, bl := (rgb>>16)&0xff, (rgb>>8)&0xff, rgb&0xff
			if r != g || r != bl {
				return false
			}
			edge := (x < w-1 && rgb != argb(x+1, y)) || (x > 0 && rgb != argb(x-1, y)) ||
				(y < h-1 && rgb != argb(x, y+1)) || (y > 0 && rgb != argb(x, y-1))
			if !edge {
				return false
			}
		}
	}
	return true
}
