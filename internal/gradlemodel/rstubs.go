package gradlemodel

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/android/rstub"
)

// RStub is an R class krit synthesized from a project's res/ directories
// because the R jar the model lists for it is missing (#2131).
type RStub struct {
	Project string
	// SourceSet is the androidTest source set a test stub is for; empty for
	// the module's stub, which every other source set of it compiles against.
	SourceSet string
	Namespace string
	// Dir is the Java source root holding <namespace>/R.java.
	Dir string
	// RJars are the missing R jars the stub stands in for.
	RJars []string
	// Library is the exploded AAR whose R.txt a library stub is rendered from; empty for a
	// project's stub. A library stub has no Project: the missing R jars of the sets it is
	// attached to would have held its R class.
	Library string
}

// RStubNotes are what AddRStubs has to say about a model: Warnings always
// print, Verbose only with -v.
type RStubNotes struct {
	Warnings []string
	Verbose  []string
}

// missingRJars returns the source set's R jars that are not on disk after
// resolveRClassJars looked for them.
func missingRJars(set SourceSet) []string {
	var out []string
	for _, entry := range set.GeneratedClasspath {
		if filepath.Base(entry) != "R.jar" {
			continue
		}
		if _, err := os.Stat(entry); err != nil {
			out = append(out, entry)
		}
	}
	return out
}

// androidTestKind is the kind of an androidTest source set, whose R jar holds
// the test APK's own R class, in the test namespace (synthesizeTest).
const androidTestKind = "androidTest"

// moduleInfo is what a project's build script and manifest say about its R.
type moduleInfo struct {
	// stamp identifies the inputs below were read from: the build scripts'
	// and manifests' contents, and the source roots.
	stamp     string
	namespace string
	// resCandidates are where the module's res directories can be; resDirs are
	// those that existed when the module was last read.
	resCandidates, resDirs []string
}

// stubEntry is the last stub AddRStubs published for one module.
type stubEntry struct {
	info        moduleInfo
	fingerprint string
	dir         string
}

var (
	stubMu sync.Mutex
	// stubMemo maps a module (build root and project path) to its last stub,
	// so a run that loads the model several times renders and writes each
	// stub once. A changed fingerprint replaces the module's entry.
	stubMemo = map[string]stubEntry{}
)

// AddRStubs adds a stub R class to the generated source roots of the source
// sets of every project whose main R jar is missing, so FIR resolves R
// references on a checkout that never ran AGP's resource tasks, and records the
// stubs in m.RStubs. modelDir locates the build root, whose gradle.properties
// sets android.nonTransitiveRClass. Only the projects a scan of scanPaths
// compiles (CompileContext) and their transitive project dependencies are
// looked at; no scan paths mean the whole model.
//
// A project whose main R jar exists gets no stub, even when its unit-test R
// jar is missing: a stub would shadow the real R, which also holds the
// resources a build generates.
//
// With non-transitive R classes (AGP's default since 8.0), a stub holds only
// its module's resources; otherwise it also holds its project dependencies',
// transitively. Either way a source set also gets the stubs of the projects it
// depends on, as their R jars would be on its classpath.
//
// Only FIR and oracle request paths call it: it stats res/ trees and writes
// under $KRIT_HOME/rstubs. A project with every R jar on disk is left as is.
func (m *Model) AddRStubs(modelDir string, scanPaths []string) RStubNotes {
	if m == nil || m.rStubsAdded {
		return RStubNotes{}
	}
	m.rStubsAdded = true
	pass := newStubPass(m, ModelRoot(modelDir, scanPaths))
	pass.scope = pass.scopeOf(scanPaths)
	for i := range m.Projects {
		if !pass.scope[m.Projects[i].Path] {
			continue
		}
		if err := pass.synthesize(&m.Projects[i]); err != nil {
			pass.notes.Warnings = append(pass.notes.Warnings, fmt.Sprintf("R stubs: no krit home directory (%v); set KRIT_HOME", err))
			return pass.notes
		}
		if err := pass.synthesizeTests(&m.Projects[i]); err != nil {
			pass.notes.Warnings = append(pass.notes.Warnings, fmt.Sprintf("R stubs: no krit home directory (%v); set KRIT_HOME", err))
			return pass.notes
		}
	}
	if err := pass.synthesizeLibraries(); err != nil {
		pass.notes.Warnings = append(pass.notes.Warnings, fmt.Sprintf("R stubs: no krit home directory (%v); set KRIT_HOME", err))
		return pass.notes
	}
	if pass.wrote {
		rstub.SweepTemp(pass.root)
		rstub.SweepModules(pass.root)
	}
	if len(pass.stubOf) > 0 || len(pass.libDirs) > 0 {
		pass.attach()
	}
	return pass.notes
}

// stubPass is one AddRStubs run over a model.
type stubPass struct {
	model     *Model
	buildRoot string
	byPath    map[string]*Project
	// scope holds the paths of the projects this pass stubs and attaches to.
	scope map[string]bool
	infos map[string]moduleInfo
	scans map[string]resScan
	// missing holds each source set's missing R jars, by project path and set index.
	missing map[string][][]string
	// rootNonTransitive is android.nonTransitiveRClass in the root gradle.properties, when rootSet.
	rootNonTransitive, rootSet bool
	root                       string
	wrote                      bool
	stubOf                     map[string]string
	notes                      RStubNotes
	// compiledTests are the androidTest sets the scan compiles, as project path + "\x00" + set name.
	compiledTests map[string]bool
	// libStubOf maps an exploded AAR to its library stub's root ("" when it could not be written).
	libStubOf map[string]string
	// libDirs are the library stub roots each source set gets (synthesizeLibraries).
	libDirs map[*SourceSet][]string
}

func newStubPass(m *Model, buildRoot string) *stubPass {
	pass := &stubPass{
		model: m, buildRoot: buildRoot, byPath: make(map[string]*Project, len(m.Projects)),
		infos: map[string]moduleInfo{}, scans: map[string]resScan{}, missing: map[string][][]string{}, stubOf: map[string]string{},
		libStubOf: map[string]string{}, libDirs: map[*SourceSet][]string{},
	}
	for i := range m.Projects {
		pass.byPath[m.Projects[i].Path] = &m.Projects[i]
	}
	pass.rootNonTransitive, pass.rootSet = nonTransitiveProperty(filepath.Join(buildRoot, "gradle.properties"))
	return pass
}

// scopeOf is the projects whose source sets a scan of scanPaths compiles, and
// their transitive project dependencies. It also records the androidTest sets
// the scan compiles, the only ones that get a test stub (synthesizeTests).
func (pass *stubPass) scopeOf(scanPaths []string) map[string]bool {
	scope := map[string]bool{}
	pass.compiledTests = map[string]bool{}
	for _, project := range pass.model.CompileContext(scanPaths).Projects {
		for _, set := range project.SourceSets {
			scope[project.Path] = true
			if set.Kind == androidTestKind {
				pass.compiledTests[project.Path+"\x00"+set.Name] = true
			}
			for _, dep := range projectDepClosure(project.Path, set.ProjectDeps, pass.byPath) {
				scope[dep.Path] = true
			}
		}
	}
	return scope
}

const nonTransitiveRClass = "android.nonTransitiveRClass"

func (pass *stubPass) info(p *Project) moduleInfo {
	if info, ok := pass.infos[p.Path]; ok {
		return info
	}
	info := readModuleInfo(pass.buildRoot, p)
	pass.infos[p.Path] = info
	return info
}

// resScan is one read of a project's resources: the symbols and the fingerprint of what they
// were parsed from.
type resScan struct {
	symbols     *rstub.Symbols
	fingerprint string
}

// scan reads the project's resources once per pass, so a stub is rendered from the same read its
// fingerprint names.
func (pass *stubPass) scan(p *Project) resScan {
	if scan, ok := pass.scans[p.Path]; ok {
		return scan
	}
	symbols, fp := rstub.Scan(pass.info(p).resDirs)
	scan := resScan{symbols: symbols, fingerprint: fp}
	pass.scans[p.Path] = scan
	return scan
}

// nonTransitive is android.nonTransitiveRClass for the project: the root
// gradle.properties, else the module's, else true (AGP 8's default).
func (pass *stubPass) nonTransitive(p *Project) bool {
	if pass.rootSet {
		return pass.rootNonTransitive
	}
	if value, ok := nonTransitiveProperty(filepath.Join(p.Dir, "gradle.properties")); ok {
		return value
	}
	return true
}

// rJars records each source set's missing R jars and returns the project's,
// without androidTest's, when its main R jar is among them; nil otherwise, as a
// project gets a stub only then. An androidTest set's R jar is the test R class
// synthesizeTest stands in for.
func (pass *stubPass) rJars(p *Project) []string {
	var out []string
	mainMissing := false
	perSet := make([][]string, len(p.SourceSets))
	for i, set := range p.SourceSets {
		perSet[i] = missingRJars(set)
		if set.Kind == androidTestKind {
			continue
		}
		mainMissing = mainMissing || (len(perSet[i]) > 0 && (set.Kind == "main" || set.Kind == ""))
		for _, jar := range perSet[i] {
			if !slices.Contains(out, jar) {
				out = append(out, jar)
			}
		}
	}
	pass.missing[p.Path] = perSet
	if !mainMissing {
		return nil
	}
	return out
}

// synthesize writes the project's stub when its R jar is missing. Its only
// error is that there is no krit home to write under.
func (pass *stubPass) synthesize(project *Project) error {
	rJars := pass.rJars(project)
	if len(rJars) == 0 {
		return nil
	}
	info := pass.info(project)
	key := rstub.ModuleKey(pass.buildRoot, project.Path)
	if reason := namespaceProblem(info.namespace); reason != "" {
		// Remember the read, so later loads skip the build script while it is unchanged.
		storeStub(key, stubEntry{info: info})
		pass.notes.Verbose = append(pass.notes.Verbose, fmt.Sprintf("project %s: no R stub: %s", project.Path, reason))
		return nil
	}
	var deps []*Project
	nonTransitive := pass.nonTransitive(project)
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%t\x00%s\x00", info.namespace, nonTransitive, pass.scan(project).fingerprint)
	var libs []aarLibrary
	if !nonTransitive {
		deps, libs = pass.transitiveInputs(project, pass.mainLibraries(project), h)
	}
	fingerprint := hex.EncodeToString(h.Sum(nil))
	dir := cachedStubDir(key, fingerprint)
	if dir == "" {
		if pass.root == "" {
			root, err := rstub.Root()
			if err != nil {
				return err
			}
			pass.root = root
		}
		symbols := rstub.NewSymbols()
		symbols.Merge(pass.scan(project).symbols)
		for _, dep := range deps {
			symbols.Merge(pass.scan(dep).symbols)
		}
		for _, lib := range libs {
			symbols.Merge(lib.symbols)
		}
		var err error
		if dir, err = rstub.Write(pass.root, key, info.namespace, rstub.JavaSource(info.namespace, symbols)); err != nil {
			pass.notes.Warnings = append(pass.notes.Warnings, fmt.Sprintf("project %s: R stub: %v", project.Path, err))
			return nil
		}
		pass.wrote = true
		storeStub(key, stubEntry{info: info, fingerprint: fingerprint, dir: dir})
	}
	pass.stubOf[project.Path] = dir
	pass.model.RStubs = append(pass.model.RStubs, RStub{Project: project.Path, Namespace: info.namespace, Dir: dir, RJars: rJars})
	return nil
}

// transitiveInputs are what a transitive R class of the project holds besides its own resources:
// its project dependencies, transitively, and the Android libraries libs. Each one's fingerprint is
// written to h.
func (pass *stubPass) transitiveInputs(project *Project, libs []aarLibrary, h io.Writer) ([]*Project, []aarLibrary) {
	deps := projectDepClosure(project.Path, mainDeps(project), pass.byPath)
	for _, dep := range deps {
		fmt.Fprintf(h, "%s\x00%s\x00", dep.Path, pass.scan(dep).fingerprint)
	}
	for _, lib := range libs {
		fmt.Fprintf(h, "aar\x00%s\x00%s\x00", lib.dir, lib.fingerprint)
	}
	return deps, libs
}

// synthesizeTests writes a test R stub for each androidTest source set of the
// project whose R jar is missing, and adds it to that set's generated roots.
// AGP compiles a test APK's R class in its test namespace: the one the model
// exports for the set (a testNamespace, or a convention plugin's), else the
// main namespace plus ".test", AGP's default. It holds the set's res
// directories, the model's or src/androidTest[<Variant parts>]/res, and the
// module's own, which a library's test APK merges in; an application's does
// not, so there its fields can only hide an unresolved reference, never add
// one. The stub is in another package than the main R, so it is written
// whether or not the main R jar exists. Its only error is that there is no
// krit home to write under.
func (pass *stubPass) synthesizeTests(project *Project) error {
	perSet := pass.missing[project.Path]
	for j := range project.SourceSets {
		set := &project.SourceSets[j]
		if set.Kind != androidTestKind || j >= len(perSet) || len(perSet[j]) == 0 || !pass.compiledTests[project.Path+"\x00"+set.Name] {
			continue
		}
		namespace := set.Namespace
		if namespace == "" {
			main := pass.info(project).namespace
			if namespaceProblem(main) != "" {
				// The module's own note says why; the test namespace derives from it.
				continue
			}
			namespace = main + ".test"
		}
		if reason := namespaceProblem(namespace); reason != "" {
			pass.notes.Verbose = append(pass.notes.Verbose, fmt.Sprintf("project %s: no R stub for %s: %s", project.Path, set.Name, reason))
			continue
		}
		resDirs := set.ResDirs
		if len(resDirs) == 0 {
			for _, name := range VariantNameComponents(set.Variant, true) {
				resDirs = append(resDirs, filepath.Join(project.Dir, "src", androidTestKind+strings.ToUpper(name[:1])+name[1:], "res"))
			}
			resDirs = append([]string{filepath.Join(project.Dir, "src", androidTestKind, "res")}, resDirs...)
		}
		own, ownFingerprint := rstub.Scan(rstub.ExistingDirs(resDirs))
		main := pass.scan(project)
		h := sha256.New()
		fmt.Fprintf(h, "test\x00%s\x00%s\x00%s\x00", namespace, ownFingerprint, main.fingerprint)
		// With transitive R classes a test R also holds the module's dependencies' resources, as its stub does.
		var deps []*Project
		var libs []aarLibrary
		if !pass.nonTransitive(project) {
			deps, libs = pass.transitiveInputs(project, pass.libraries(set), h)
		}
		fingerprint := hex.EncodeToString(h.Sum(nil))
		key := rstub.ModuleKey(pass.buildRoot, project.Path+"\x00"+set.Name)
		dir := cachedStubDir(key, fingerprint)
		if dir == "" {
			if pass.root == "" {
				root, err := rstub.Root()
				if err != nil {
					return err
				}
				pass.root = root
			}
			symbols := rstub.NewSymbols()
			symbols.Merge(own)
			symbols.Merge(main.symbols)
			for _, dep := range deps {
				symbols.Merge(pass.scan(dep).symbols)
			}
			for _, lib := range libs {
				symbols.Merge(lib.symbols)
			}
			var err error
			if dir, err = rstub.Write(pass.root, key, namespace, rstub.JavaSource(namespace, symbols)); err != nil {
				pass.notes.Warnings = append(pass.notes.Warnings, fmt.Sprintf("project %s: R stub for %s: %v", project.Path, set.Name, err))
				continue
			}
			pass.wrote = true
			storeStub(key, stubEntry{fingerprint: fingerprint, dir: dir})
		}
		if !slices.Contains(set.GeneratedSourceDirs, dir) {
			set.GeneratedSourceDirs = append(set.GeneratedSourceDirs, dir)
		}
		pass.model.RStubs = append(pass.model.RStubs, RStub{Project: project.Path, SourceSet: set.Name, Namespace: namespace, Dir: dir, RJars: perSet[j]})
	}
	return nil
}

// attach adds to each source set in scope its project's stub, when the set's
// R jar is missing, the stubs of the projects it depends on, and, when its R jar
// is missing, those of the Android libraries on its classpath. Only projects
// whose main R jar is missing have a stub.
func (pass *stubPass) attach() {
	for i := range pass.model.Projects {
		project := &pass.model.Projects[i]
		if !pass.scope[project.Path] {
			continue
		}
		perSet := pass.missing[project.Path]
		for j := range project.SourceSets {
			set := &project.SourceSets[j]
			var dirs []string
			missing := j < len(perSet) && len(perSet[j]) > 0
			if own := pass.stubOf[project.Path]; own != "" && missing {
				dirs = append(dirs, own)
			}
			if set.Kind == androidTestKind && !missing && len(set.GeneratedClasspath) > 0 {
				// A built test R jar holds its dependencies' R classes, which a stub would only shadow.
				continue
			}
			for _, dep := range projectDepClosure(project.Path, set.ProjectDeps, pass.byPath) {
				if dir := pass.stubOf[dep.Path]; dir != "" {
					dirs = append(dirs, dir)
				}
			}
			dirs = append(dirs, pass.libDirs[set]...)
			for _, dir := range dirs {
				if !slices.Contains(set.GeneratedSourceDirs, dir) {
					set.GeneratedSourceDirs = append(set.GeneratedSourceDirs, dir)
				}
			}
		}
	}
}

// namespaceProblem says why namespace cannot name a stub's package; "" when it can.
func namespaceProblem(namespace string) string {
	switch {
	case namespace == "":
		return "the Gradle model lists no namespace (rerun kritExportModel with this krit's plugin), and there is no literal android.namespace in its build script and no manifest package"
	case !rstub.ValidNamespace(namespace):
		return fmt.Sprintf("namespace %q is not a Java package name", namespace)
	}
	return ""
}

// cachedStubDir is the module's memoized stub root when its fingerprint is
// still fingerprint and the root is on disk; "" otherwise.
func cachedStubDir(key, fingerprint string) string {
	stubMu.Lock()
	cached, ok := stubMemo[key]
	stubMu.Unlock()
	if !ok || cached.fingerprint != fingerprint || cached.dir == "" {
		return ""
	}
	info, err := os.Stat(cached.dir)
	if err != nil {
		return ""
	}
	// A long-lived process keeps the root it reuses fresh, so no other process's GC removes it.
	if time.Since(info.ModTime()) > time.Minute {
		rstub.Touch(cached.dir)
	}
	return cached.dir
}

func storeStub(key string, entry stubEntry) {
	stubMu.Lock()
	stubMemo[key] = entry
	stubMu.Unlock()
}

// readModuleInfo reads the project's namespace and res directories, reusing
// the last read while its build scripts, manifests, source roots and variants
// are unchanged. Which res directories exist is checked on every read.
//
// The res directories are main's, those beside the main source roots, and
// those of the source sets the main sets' variant is named from (build type,
// flavors and their combinations). A model that names no variant gets the
// first two only.
//
// A model the Gradle plugin exported from AGP's Variant API lists the main
// sets' res directories and namespace (SourceSet.ResDirs, Namespace), and
// those are used as they are: a namespace a convention plugin sets is then
// known (#2131). An older model carries the variant name but not its flavor
// and build-type names, so those sets come from splitting the name on
// camelCase words. With flavors free and freeTier, variant freeTierDebug
// also pulls in src/free/res, which belongs to another variant. Such extra
// fields can only hide an unresolved-reference finding, never add a false
// one. Without an exported namespace, it is read from the build script or
// the manifest.
func readModuleInfo(buildRoot string, p *Project) moduleInfo {
	var roots, sets, exportedRes []string
	exportedNamespace := ""
	for _, set := range p.SourceSets {
		if set.Kind == "main" || set.Kind == "" {
			roots = append(roots, set.SourceDirs...)
			sets = append(sets, VariantNameComponents(set.Variant, true)...)
			for _, dir := range set.ResDirs {
				if !slices.Contains(exportedRes, dir) {
					exportedRes = append(exportedRes, dir)
				}
			}
			if exportedNamespace == "" {
				exportedNamespace = set.Namespace
			}
		}
	}
	var stamp strings.Builder
	for _, name := range []string{"build.gradle.kts", "build.gradle", filepath.Join("src", "main", "AndroidManifest.xml"), "AndroidManifest.xml"} {
		// Contents, not size and time: an edit can keep both.
		if data, err := os.ReadFile(filepath.Join(p.Dir, name)); err == nil {
			fmt.Fprintf(&stamp, "%s\x00%x\x00", name, sha256.Sum256(data))
		}
	}
	stamp.WriteString(strings.Join(roots, "\x00"))
	stamp.WriteString("\x00\x00" + strings.Join(sets, "\x00"))
	stamp.WriteString("\x00\x00" + exportedNamespace + "\x00\x00" + strings.Join(exportedRes, "\x00"))
	key := rstub.ModuleKey(buildRoot, p.Path)
	stubMu.Lock()
	cached, ok := stubMemo[key]
	stubMu.Unlock()
	if ok && cached.info.stamp == stamp.String() {
		info := cached.info
		info.resDirs = rstub.ExistingDirs(info.resCandidates)
		return info
	}
	info := moduleInfo{stamp: stamp.String(), resCandidates: exportedRes}
	if len(exportedRes) == 0 {
		info.resCandidates = rstub.ResDirCandidates(p.Dir, roots, sets)
	}
	info.resDirs = rstub.ExistingDirs(info.resCandidates)
	info.namespace = exportedNamespace
	if info.namespace == "" {
		info.namespace, _ = rstub.Namespace(p.Dir)
	}
	return info
}

// mainDeps are the project dependencies of the project's main source sets.
func mainDeps(p *Project) []string {
	var out []string
	for _, set := range p.SourceSets {
		if set.Kind == "main" || set.Kind == "" {
			out = append(out, set.ProjectDeps...)
		}
	}
	return out
}

// projectDepClosure returns the projects deps name and, transitively, those
// their main source sets depend on, in first-visit order, without self.
func projectDepClosure(self string, deps []string, byPath map[string]*Project) []*Project {
	seen := map[string]bool{self: true}
	var out []*Project
	var visit func(deps []string)
	visit = func(deps []string) {
		for _, dep := range deps {
			if seen[dep] {
				continue
			}
			seen[dep] = true
			if next := byPath[dep]; next != nil {
				out = append(out, next)
				visit(mainDeps(next))
			}
		}
	}
	visit(deps)
	return out
}

// nonTransitiveProperty reads android.nonTransitiveRClass from a
// gradle.properties file. ok is false when the file or the key is absent.
func nonTransitiveProperty(path string) (value, ok bool) {
	const key = nonTransitiveRClass
	file, err := os.Open(path)
	if err != nil {
		return false, false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		// The key ends at the first '=', ':' or whitespace (the Java properties format).
		i := strings.IndexAny(line, "=: \t\f")
		if i < 0 || line[:i] != key {
			continue
		}
		rest := strings.TrimLeft(line[i:], " \t\f")
		if rest != "" && (rest[0] == '=' || rest[0] == ':') {
			rest = rest[1:]
		}
		value, ok = strings.EqualFold(strings.TrimSpace(rest), "true"), true
	}
	return value, ok
}
