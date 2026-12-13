package rules

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// Port of Android Lint 32.4.1's MissingOnPlayFromSearch (AndroidAutoDetector).
//
// The detector marks an app as an Android Auto media app when a manifest <meta-data> named
// com.google.android.gms.car.application points at an @xml/<name> resource and an XML resource file of that name holds
// an <automotiveApp> with a <uses name="media"/> child. Only then does it visit the sources: every class that is not
// abstract and extends android.media.session.MediaSession.Callback or
// android.support.v4.media.session.MediaSessionCompat.Callback (the AndroidX media library keeps that package), and
// reports at the class name when no method onPlayFromSearch(String, Bundle) is declared anywhere in the class body.
// The intent-filter for MEDIA_PLAY_FROM_SEARCH that the issue text mentions is not part of the condition.

const (
	missingOnPlayFromSearchMessage = "This class does not override `onPlayFromSearch` from `MediaSession.Callback`" +
		" The method should be overridden and implemented to support Voice search on Android Auto."
)

// mediaSessionCallbackClasses are the detector's applicableSuperClasses.
var mediaSessionCallbackClasses = map[string]bool{
	"android.media.session.MediaSession.Callback":                  true,
	"android.support.v4.media.session.MediaSessionCompat.Callback": true,
}

// MissingOnPlayFromSearchRule mirrors Lint's MissingOnPlayFromSearch: a MediaSession callback of an Android Auto media
// app that does not implement voice search.
type MissingOnPlayFromSearchRule struct {
	ValuesResourceBase
	AndroidRule
}

// Confidence reports a medium base confidence: the callback supertype is resolved from imports and project sources.
func (r *MissingOnPlayFromSearchRule) Confidence() float64 { return api.ConfidenceMedium }

// ReadsSourcesFor reports whether a res directory of idx makes its module an Android Auto media app: otherwise the
// rule reports nothing whatever the sources hold, and the directory's cache entry stays source-free.
func (r *MissingOnPlayFromSearchRule) ReadsSourcesFor(idx *android.ResourceIndex) bool {
	if idx == nil {
		return false
	}
	for _, resDir := range idx.ResDirs {
		if autoMediaAppResDir(resDir) {
			return true
		}
	}
	return false
}

// ResourceBuildInfoReads: the car application meta-data is read from the manifest of the res directory's source set
// and from the module's main manifest.
func (r *MissingOnPlayFromSearchRule) ResourceBuildInfoReads(resDir string) ResourceBuildInfoReads {
	return ResourceBuildInfoReads{Files: autoManifestPaths(resDir)}
}

// ResourceBuildInfoReadsAreLocal: it reads the manifests of the res directory's own module.
func (r *MissingOnPlayFromSearchRule) ResourceBuildInfoReadsAreLocal() {}

func (r *MissingOnPlayFromSearchRule) check(ctx *api.Context) {
	idx := ctx.ResourceIndex
	if idx == nil || len(ctx.ParsedFiles) == 0 {
		return
	}
	modules := map[string]bool{}
	for _, resDir := range idx.ResDirs {
		if autoMediaAppResDir(resDir) {
			modules[onClickModuleDir(ctx, resDir)] = true
		}
	}
	if len(modules) == 0 {
		return
	}
	files := make([]*scanner.File, 0, len(ctx.ParsedFiles))
	for _, file := range ctx.ParsedFiles {
		if file == nil || file.FlatTree == nil || isProjectTestFile(ctx, file.Path) {
			continue
		}
		if file.Language != scanner.LangKotlin && file.Language != scanner.LangJava {
			continue
		}
		files = append(files, file)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	var classes *lintSourceIndex
	for _, file := range files {
		inModule := false
		for module := range modules {
			if module == "" || onClickSameModule(ctx, file.Path, module) {
				inModule = true
				break
			}
		}
		if !inModule {
			continue
		}
		if classes == nil {
			classes = lintSourceClasses(ctx.ParsedFiles)
		}
		for _, n := range autoCallbackCandidates(file) {
			if !autoExtendsMediaSessionCallback(file, n, classes) || autoDeclaresOnPlayFromSearch(file, n) {
				continue
			}
			if name := autoClassNameNode(file, n); name != 0 {
				ctx.Emit(lintFindingAtNodeIn(file, name, missingOnPlayFromSearchMessage))
			}
		}
	}
}

// autoManifestPaths are the manifests the rule reads for a res directory: its source set's and the module's main one.
func autoManifestPaths(resDir string) []string {
	own := resSourceSetManifest(resDir)
	main := translucentManifestPath(resDir)
	if main == own {
		return []string{own}
	}
	return []string{own, main}
}

// autoMediaAppResDir reports whether the res directory holds the Android Auto descriptor its module's manifest names,
// and that descriptor declares the media use: the detector's mIsAutomotiveMediaApp. Like the detector, only the first
// car application meta-data that names an @xml/ resource counts.
func autoMediaAppResDir(resDir string) bool {
	name := ""
	for _, path := range autoManifestPaths(resDir) {
		if name = autoCarMetadataResource(manifestRoot(&Manifest{Path: path})); name != "" {
			break
		}
	}
	if name == "" {
		return false
	}
	dirs, err := os.ReadDir(resDir)
	if err != nil {
		return false
	}
	for _, dir := range dirs {
		if !dir.IsDir() || dir.Name() != "xml" && !strings.HasPrefix(dir.Name(), "xml-") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(resDir, dir.Name(), name))
		if err != nil || !bytes.Contains(data, []byte("automotiveApp")) {
			continue
		}
		root, err := android.ParseXMLAST(context.Background(), data)
		if err == nil && automotiveAppUsesMedia(root) {
			return true
		}
	}
	return false
}

// autoCarMetadataResource returns the file name of the @xml/ resource the first car application <meta-data> of the
// manifest points at, or "".
func autoCarMetadataResource(node *android.XMLNode) string {
	if node == nil {
		return ""
	}
	if node.Tag == "meta-data" && node.Attr("android:name") == carApplicationMetadataName {
		if res, ok := strings.CutPrefix(node.Attr("android:resource"), "@xml/"); ok {
			return res + ".xml"
		}
	}
	for _, child := range node.Children {
		if name := autoCarMetadataResource(child); name != "" {
			return name
		}
	}
	return ""
}

// autoCallbackCandidates lists the class-like nodes of the file the detector visits: classes and objects, Kotlin
// object expressions, and Java anonymous classes.
func autoCallbackCandidates(file *scanner.File) []uint32 {
	var nodes []uint32
	for _, t := range []string{"class_declaration", "object_declaration", "object_literal", "object_creation_expression"} {
		file.FlatWalkNodes(0, t, func(n uint32) { nodes = append(nodes, n) })
	}
	sort.Slice(nodes, func(i, j int) bool { return file.FlatStartByte(nodes[i]) < file.FlatStartByte(nodes[j]) })
	return nodes
}

// autoExtendsMediaSessionCallback reports whether a class-like node that is not abstract has a MediaSession callback
// superclass, written directly or reached through classes declared in the project sources.
func autoExtendsMediaSessionCallback(file *scanner.File, n uint32, classes *lintSourceIndex) bool {
	switch file.FlatType(n) {
	case "class_declaration":
		if lintDeclaresInterface(file, n) || autoIsAbstract(file, n) {
			return false
		}
	case "object_creation_expression":
		if _, ok := file.FlatFindChild(n, "class_body"); !ok {
			return false
		}
	}
	for _, super := range lintSupertypeNames(file, n) {
		for fqn := range mediaSessionCallbackClasses {
			if lintTypeRefMatches(file, super, fqn) {
				return true
			}
		}
		if _, c := classes.resolve(file, super); c != nil && classes.extendsTarget(c, mediaSessionCallbackClasses) {
			return true
		}
	}
	return false
}

// autoClassNameNode is the detector's name location: the class or object name, the `object` keyword of a Kotlin object
// expression, or the type of a Java anonymous class.
func autoClassNameNode(file *scanner.File, n uint32) uint32 {
	if file.FlatType(n) == "object_declaration" {
		if name, ok := file.FlatFindChild(n, "type_identifier"); ok {
			return name
		}
		return 0
	}
	return lintClassNameNode(file, n)
}

// autoIsAbstract reports an abstract or sealed class (Kotlin) or an abstract class (Java).
func autoIsAbstract(file *scanner.File, n uint32) bool {
	mods, ok := file.FlatFindChild(n, "modifiers")
	if !ok {
		return false
	}
	for child := file.FlatFirstChild(mods); child != 0; child = file.FlatNextSib(child) {
		if strings.Contains(file.FlatType(child), "annotation") {
			continue
		}
		switch strings.TrimSpace(file.FlatNodeText(child)) {
		case "abstract", "sealed":
			return true
		}
	}
	return false
}

// autoDeclaresOnPlayFromSearch reports whether a method onPlayFromSearch(String, Bundle) is declared anywhere in the
// class body, nested classes included, as the detector's visitor finds it.
func autoDeclaresOnPlayFromSearch(file *scanner.File, n uint32) bool {
	found := false
	for _, t := range []string{"function_declaration", "method_declaration"} {
		file.FlatWalkNodes(n, t, func(fn uint32) {
			if found || extractIdentifierFlat(file, fn) != "onPlayFromSearch" {
				return
			}
			types := autoParameterTypes(file, fn)
			found = len(types) == 2 && autoTypeIs(types[0], "String", "java.lang.String", "kotlin.String") &&
				autoTypeIs(types[1], "Bundle", "android.os.Bundle")
		})
	}
	return found
}

// autoParameterTypes returns the written parameter types of a Kotlin function or Java method, without nullability.
func autoParameterTypes(file *scanner.File, fn uint32) []string {
	var types []string
	if params, ok := file.FlatFindChild(fn, "formal_parameters"); ok {
		for p := file.FlatFirstChild(params); p != 0; p = file.FlatNextSib(p) {
			switch file.FlatType(p) {
			case "formal_parameter":
				typ := ""
				for c := file.FlatFirstChild(p); c != 0; c = file.FlatNextSib(c) {
					if file.FlatIsNamed(c) && file.FlatType(c) != "modifiers" {
						typ = file.FlatNodeText(c)
						break
					}
				}
				types = append(types, strings.TrimSpace(typ))
			case "spread_parameter":
				types = append(types, "...")
			}
		}
		return types
	}
	params, ok := file.FlatFindChild(fn, "function_value_parameters")
	if !ok {
		return nil
	}
	for p := file.FlatFirstChild(params); p != 0; p = file.FlatNextSib(p) {
		if file.FlatType(p) != "parameter" {
			continue
		}
		_, typ, _ := strings.Cut(file.FlatNodeText(p), ":")
		types = append(types, strings.TrimSuffix(strings.TrimSpace(typ), "?"))
	}
	return types
}

func autoTypeIs(typ string, names ...string) bool {
	typ = strings.Join(strings.Fields(typ), "")
	for _, name := range names {
		if typ == name {
			return true
		}
	}
	return false
}
