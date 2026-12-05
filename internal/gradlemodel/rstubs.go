package gradlemodel

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
	Project   string
	Namespace string
	// Dir is the Java source root holding <namespace>/R.java.
	Dir string
	// RJars are the missing R jars the stub stands in for.
	RJars []string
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

// stubTarget reports whether a source set gets R stubs. androidTest sets have
// their own test namespace and res/, which stubs do not cover yet.
func stubTarget(set SourceSet) bool { return set.Kind != "androidTest" }

// moduleInfo is what a project's build script and manifest say about its R.
type moduleInfo struct {
	// stamp identifies the inputs below were read from: the build scripts'
	// and manifests' sizes and modification times, and the source roots.
	stamp     string
	namespace string
	resDirs   []string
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
	pass := newStubPass(m, ModelRoot(modelDir, nil))
	pass.scope = pass.scopeOf(scanPaths)
	for i := range m.Projects {
		if !pass.scope[m.Projects[i].Path] {
			continue
		}
		if err := pass.synthesize(&m.Projects[i]); err != nil {
			pass.notes.Warnings = append(pass.notes.Warnings, fmt.Sprintf("R stubs: no krit home directory (%v); set KRIT_HOME", err))
			return pass.notes
		}
	}
	if pass.wrote {
		rstub.SweepTemp(pass.root)
		rstub.SweepModules(pass.root)
	}
	if len(pass.stubOf) > 0 {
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
	scans map[string]string
	// missing holds each source set's missing R jars, by project path and set index.
	missing map[string][][]string
	// rootNonTransitive is android.nonTransitiveRClass in the root gradle.properties, when rootSet.
	rootNonTransitive, rootSet bool
	root                       string
	wrote                      bool
	stubOf                     map[string]string
	notes                      RStubNotes
}

func newStubPass(m *Model, buildRoot string) *stubPass {
	pass := &stubPass{
		model: m, buildRoot: buildRoot, byPath: make(map[string]*Project, len(m.Projects)),
		infos: map[string]moduleInfo{}, scans: map[string]string{}, missing: map[string][][]string{}, stubOf: map[string]string{},
	}
	for i := range m.Projects {
		pass.byPath[m.Projects[i].Path] = &m.Projects[i]
	}
	pass.rootNonTransitive, pass.rootSet = gradleBoolProperty(filepath.Join(buildRoot, "gradle.properties"), nonTransitiveRClass)
	return pass
}

// scopeOf is the projects whose source sets a scan of scanPaths compiles, and
// their transitive project dependencies.
func (pass *stubPass) scopeOf(scanPaths []string) map[string]bool {
	scope := map[string]bool{}
	for _, project := range pass.model.CompileContext(scanPaths).Projects {
		for _, set := range project.SourceSets {
			scope[project.Path] = true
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

func (pass *stubPass) fingerprint(p *Project) string {
	if fp, ok := pass.scans[p.Path]; ok {
		return fp
	}
	_, fp := rstub.Scan(pass.info(p).resDirs)
	pass.scans[p.Path] = fp
	return fp
}

// nonTransitive is android.nonTransitiveRClass for the project: the root
// gradle.properties, else the module's, else true (AGP 8's default).
func (pass *stubPass) nonTransitive(p *Project) bool {
	if pass.rootSet {
		return pass.rootNonTransitive
	}
	if value, ok := gradleBoolProperty(filepath.Join(p.Dir, "gradle.properties"), nonTransitiveRClass); ok {
		return value
	}
	return true
}

// rJars records the project's missing R jars, without androidTest's, and
// returns them when its main R jar is among them; nil otherwise, as a project
// gets a stub only then.
func (pass *stubPass) rJars(p *Project) []string {
	var out []string
	mainMissing := false
	perSet := make([][]string, len(p.SourceSets))
	for i, set := range p.SourceSets {
		if !stubTarget(set) {
			continue
		}
		perSet[i] = missingRJars(set)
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
	fmt.Fprintf(h, "%s\x00%t\x00%s\x00", info.namespace, nonTransitive, pass.fingerprint(project))
	if !nonTransitive {
		deps = projectDepClosure(project.Path, mainDeps(project), pass.byPath)
		for _, dep := range deps {
			fmt.Fprintf(h, "%s\x00%s\x00", dep.Path, pass.fingerprint(dep))
		}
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
		symbols := rstub.Collect(info.resDirs)
		for _, dep := range deps {
			symbols.Merge(rstub.Collect(pass.info(dep).resDirs))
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

// attach adds to each source set in scope its project's stub, when the set's
// R jar is missing, and the stubs of the projects it depends on. Only projects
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
			if !stubTarget(*set) {
				continue
			}
			var dirs []string
			if own := pass.stubOf[project.Path]; own != "" && j < len(perSet) && len(perSet[j]) > 0 {
				dirs = append(dirs, own)
			}
			for _, dep := range projectDepClosure(project.Path, set.ProjectDeps, pass.byPath) {
				if dir := pass.stubOf[dep.Path]; dir != "" {
					dirs = append(dirs, dir)
				}
			}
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
		return "no literal android.namespace in its build script and no manifest package"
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
// the last read while its build scripts, manifests and source roots are
// unchanged.
func readModuleInfo(buildRoot string, p *Project) moduleInfo {
	var roots []string
	for _, set := range p.SourceSets {
		if set.Kind == "main" || set.Kind == "" {
			roots = append(roots, set.SourceDirs...)
		}
	}
	var stamp strings.Builder
	for _, name := range []string{"build.gradle.kts", "build.gradle", filepath.Join("src", "main", "AndroidManifest.xml"), "AndroidManifest.xml"} {
		if info, err := os.Stat(filepath.Join(p.Dir, name)); err == nil {
			fmt.Fprintf(&stamp, "%s\x00%d\x00%d\x00", name, info.Size(), info.ModTime().UnixNano())
		}
	}
	stamp.WriteString(strings.Join(roots, "\x00"))
	key := rstub.ModuleKey(buildRoot, p.Path)
	stubMu.Lock()
	cached, ok := stubMemo[key]
	stubMu.Unlock()
	if ok && cached.info.stamp == stamp.String() {
		return cached.info
	}
	info := moduleInfo{stamp: stamp.String(), resDirs: rstub.ResDirs(p.Dir, roots)}
	info.namespace, _ = rstub.Namespace(p.Dir)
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

// gradleBoolProperty reads a boolean from a gradle.properties file. ok is false
// when the file or the key is absent.
func gradleBoolProperty(path, key string) (value, ok bool) {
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
		i := strings.IndexAny(line, "=:")
		if i < 0 || strings.TrimSpace(line[:i]) != key {
			continue
		}
		value, ok = strings.EqualFold(strings.TrimSpace(line[i+1:]), "true"), true
	}
	return value, ok
}
