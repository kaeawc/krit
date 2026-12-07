package pipeline

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/rules/api"
)

// libraryScopeResolver answers api.Context.LibraryScopeFor.
type libraryScopeResolver = func(path string) (api.LibraryScope, bool)

// libraryScopeEntry is one answer of a library scope resolver.
type libraryScopeEntry struct {
	scope api.LibraryScope
	ok    bool
}

// readsLibraryScope reports whether an active rule decides on a library's presence by the file's classpath.
func readsLibraryScope(active []*api.Rule) bool {
	for _, id := range rules.LibraryScopeRuleIDs() {
		if anyRuleNamed(active, id) {
			return true
		}
	}
	return false
}

// libraryScopeMemo holds one run's library scope, so the index phase, the cache keys and the Android phase read the
// Gradle model once and share the resolver. It also holds the run's loaded Gradle models, which the index phase's
// project index and the report attribution share. A nil memo builds both on every call.
type libraryScopeMemo struct {
	mu          sync.Mutex
	key         string
	built       bool
	resolve     libraryScopeResolver
	fingerprint string

	modelsMu sync.Mutex
	models   map[string]*gradleModelHandle
}

// gradleModelHandle reads one Gradle model directory at most once per run: its identity and its loaded projects.
type gradleModelHandle struct {
	identity func() string
	load     func() (*gradlemodel.Model, error)
	index    func() *gradlemodel.ProjectIndex
	view     func() *modelView
	// stamp checks the model's stamp against the build's current inputs (gradlemodel.InputsStampState). It reads the
	// stamp and the build inputs, never the model.
	stamp func() gradlemodel.StampState
	// logLoad logs a load error once per run.
	logLoad sync.Once
	// logUnpinned logs once per run the input that kept scans project-wide.
	logUnpinned sync.Once
}

// modelView is the lookups the library scope makes on a loaded model, built once per run.
type modelView struct {
	model *gradlemodel.Model
	index *gradlemodel.ProjectIndex
	// projects maps a Gradle path to its project.
	projects map[string]*gradlemodel.Project
	// rootOwners maps a clean source or generated source root to the paths of the projects that list it.
	rootOwners map[string][]string
	// resDeclarations reads the resource directories the projects' build scripts declare, once per run.
	resDeclarations func() resDeclarations
}

// resDeclarations are the resource directories the model's projects declare with res.srcDirs.
type resDeclarations struct {
	// owners maps a declared directory to the paths of the projects that declare it.
	owners map[string][]string
	// unresolved holds the paths of projects with a declaration that names no literal directory.
	unresolved map[string]bool
}

func newModelView(model *gradlemodel.Model, index *gradlemodel.ProjectIndex) *modelView {
	v := &modelView{model: model, index: index, projects: map[string]*gradlemodel.Project{}, rootOwners: map[string][]string{}}
	for i := range model.Projects {
		p := &model.Projects[i]
		v.projects[p.Path] = p
		for _, set := range p.SourceSets {
			for _, dirs := range [][]string{set.SourceDirs, set.GeneratedSourceDirs} {
				for _, dir := range dirs {
					if dir == "" {
						continue
					}
					dir = filepath.Clean(dir)
					if !slices.Contains(v.rootOwners[dir], p.Path) {
						v.rootOwners[dir] = append(v.rootOwners[dir], p.Path)
					}
				}
			}
		}
	}
	v.resDeclarations = sync.OnceValue(func() resDeclarations { return readResDeclarations(model) })
	return v
}

func readResDeclarations(model *gradlemodel.Model) resDeclarations {
	out := resDeclarations{owners: map[string][]string{}, unresolved: map[string]bool{}}
	for i := range model.Projects {
		p := &model.Projects[i]
		for _, name := range []string{"build.gradle.kts", "build.gradle"} {
			script := filepath.Join(p.Dir, name)
			content, err := os.ReadFile(script)
			if err != nil {
				continue
			}
			dirs, unresolved := android.DeclaredResSrcDirs(script, string(content))
			if unresolved {
				out.unresolved[p.Path] = true
			}
			for _, dir := range dirs {
				if !slices.Contains(out.owners[dir], p.Path) {
					out.owners[dir] = append(out.owners[dir], p.Path)
				}
			}
			break
		}
	}
	return out
}

// underSourceRoot reports whether a source or generated source root of a project holds path.
func (v *modelView) underSourceRoot(path string) bool {
	for dir := path; ; {
		if len(v.rootOwners[dir]) > 0 {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// resourceSharers returns the projects other than owner whose build scripts declare a resource directory that holds
// path, and ok false when a project other than owner declares one this cannot read, which may hold path.
func (v *modelView) resourceSharers(path, owner string) (sharers []*gradlemodel.Project, ok bool) {
	decl := v.resDeclarations()
	for project := range decl.unresolved {
		if project != owner {
			return nil, false
		}
	}
	seen := map[string]bool{owner: true}
	for dir := filepath.Dir(path); ; {
		for _, name := range decl.owners[dir] {
			if !seen[name] {
				seen[name] = true
				if p := v.projects[name]; p != nil {
					sharers = append(sharers, p)
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return sharers, true
		}
		dir = parent
	}
}

// sharedRoot reports whether source roots of more than one project hold path. ProjectIndex keeps one owner per
// root, so a directory two projects compile would be judged by one classpath only.
func (v *modelView) sharedRoot(path string) bool {
	owner := ""
	for dir := path; ; {
		for _, project := range v.rootOwners[dir] {
			if owner == "" {
				owner = project
			} else if project != owner {
				return true
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func newGradleModelHandle(dir string) *gradleModelHandle {
	h := &gradleModelHandle{
		identity: sync.OnceValue(func() string { return gradlemodel.Identity(dir) }),
		load: sync.OnceValues(func() (*gradlemodel.Model, error) {
			model, _, err := gradlemodel.Load(dir)
			return model, err
		}),
	}
	h.index = sync.OnceValue(func() *gradlemodel.ProjectIndex {
		if model, err := h.load(); err == nil && model != nil {
			return model.ProjectIndex()
		}
		return nil
	})
	h.view = sync.OnceValue(func() *modelView {
		model, err := h.load()
		if err != nil || model == nil || len(model.Projects) == 0 {
			return nil
		}
		return newModelView(model, h.index())
	})
	h.stamp = sync.OnceValue(func() gradlemodel.StampState {
		root, ok := gradlemodel.ModelDirRoot(dir)
		if !ok {
			return gradlemodel.StampState{}
		}
		return gradlemodel.InputsStampState(dir, root)
	})
	return h
}

// model returns the run's handle for the Gradle model in dir, or a fresh one for a nil memo.
func (m *libraryScopeMemo) model(dir string) *gradleModelHandle {
	if m == nil {
		return newGradleModelHandle(dir)
	}
	m.modelsMu.Lock()
	defer m.modelsMu.Unlock()
	if h, ok := m.models[dir]; ok {
		return h
	}
	if m.models == nil {
		m.models = map[string]*gradleModelHandle{}
	}
	h := newGradleModelHandle(dir)
	m.models[dir] = h
	return h
}

// projectIndex is the lazy file-to-project index of the Gradle model GradleModelDir picks, as GradleProjectIndex
// returns, read through the run's memo so the library scope and the index share one load. A nil memo calls
// GradleProjectIndex.
func (m *libraryScopeMemo) projectIndex(dir string, noModel bool, scanRoot string, logf func(string, ...any)) func() *gradlemodel.ProjectIndex {
	if m == nil {
		return GradleProjectIndex(dir, noModel, scanRoot, logf)
	}
	modelDir := GradleModelDir(dir, noModel, scanRoot)
	if modelDir == "" {
		return nil
	}
	h := m.model(modelDir)
	return func() *gradlemodel.ProjectIndex {
		if _, err := h.load(); err != nil && logf != nil {
			h.logLoad.Do(func() { logf("verbose: gradle model %s: %v\n", modelDir, err) })
		}
		return h.index()
	}
}

// logProjectWide logs once per run the input that makes a stamped model fall back to the project-wide check, so a
// user can see why the library scope is off.
func (m *libraryScopeMemo) logProjectWide(modelDir string, logf func(string, ...any)) {
	if m == nil || logf == nil || modelDir == "" {
		return
	}
	h := m.model(modelDir)
	if stamp := h.stamp(); stamp.Current && stamp.Unpinned != "" {
		h.logUnpinned.Do(func() {
			logf("verbose: library scope off: %s has a dynamic, range, latest or SNAPSHOT version, mavenLocal() "+
				"or a script this cannot read, so scans keep the project-wide check\n", stamp.Unpinned)
		})
	}
}

// withLibraryScopeMemo gives host a fresh per-run library scope memo unless it has one.
func withLibraryScopeMemo(host ProjectHostState) ProjectHostState {
	if host.libraryScopes == nil {
		host.libraryScopes = &libraryScopeMemo{}
	}
	return host
}

// libraryScope returns the library scope resolver for the Gradle model in modelDir and the fingerprint of that
// model, or nil and "" when no active rule reads it, there is no Gradle model or the model has no current stamp, so
// the cache keys stay as they were.
func (m *libraryScopeMemo) libraryScope(modelDir string, active []*api.Rule) (libraryScopeResolver, string) {
	if modelDir == "" || !readsLibraryScope(active) {
		return nil, ""
	}
	if m == nil {
		return buildLibraryScope(modelDir)
	}
	handle := m.model(modelDir)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.built || m.key != modelDir {
		m.resolve, m.fingerprint = libraryScopeOf(modelDir, handle)
		m.key, m.built = modelDir, true
	}
	return m.resolve, m.fingerprint
}

// withLibraryScopeKey appends the library scope fingerprint to a findings bundle rule hash, as withProjectFacts does
// for the per-file key, so a bundle does not outlive a classpath change in the Gradle model (#2108).
func withLibraryScopeKey(rulesHash, libraryScopeFP string) string {
	if libraryScopeFP == "" {
		return rulesHash
	}
	return rulesHash + "|libscope=" + libraryScopeFP
}

// setLibraryScope fills result's library scope from the scan's Gradle model.
func setLibraryScope(in IndexInput, result *IndexResult) {
	modelDir := GradleModelDir(in.GradleModelDir, in.NoGradleModel, firstPath(in.Paths))
	result.LibraryScope, result.LibraryScopeFP = in.libraryScopes.libraryScope(modelDir, in.ActiveRules)
	if result.LibraryScope == nil && readsLibraryScope(in.ActiveRules) {
		in.libraryScopes.logProjectWide(modelDir, in.logf)
	}
}

// withLibraryScope hands the dispatcher the library scope resolver when a rule reads it, and folds the Gradle model
// into the cache key so cached findings follow a change to a module's classpath.
func (in AndroidInput) withLibraryScope() AndroidInput {
	if in.Dispatcher == nil {
		return in
	}
	resolve, fingerprint := in.libraryScopes.libraryScope(in.gradleModelDir, in.ActiveRules)
	if resolve == nil {
		return in
	}
	in.Dispatcher.SetLibraryScopeResolver(resolve)
	if in.RuleHash != "" {
		in.RuleHash = withLibraryScopeKey(in.RuleHash, fingerprint)
	}
	return in
}

// buildLibraryScope returns a resolver from a path to the resolved classpath of the source sets that compile it, read
// from the Gradle model in modelDir, and a fingerprint of what the answers depend on: gradlemodel.Identity of that
// model, its stamp and whether the build includes other builds. Only a model whose stamp (`krit gradle-model key
// --write`) matches the build's current inputs gets a scope. Without one, or with a stale one, it returns nil and "",
// so every file reads the project-wide declared dependencies and the cache keys are those of a scan without a scope.
// The scope reads only the model's classpath paths, never the jars. A Bazel model gets nil and "": its compile jars
// are header and ijar outputs whose paths do not prove a Maven coordinate, so those scans keep the project-wide view.
func buildLibraryScope(modelDir string) (libraryScopeResolver, string) {
	return libraryScopeOf(modelDir, newGradleModelHandle(modelDir))
}

// libraryScopeOf is buildLibraryScope reading the model through handle.
func libraryScopeOf(modelDir string, handle *gradleModelHandle) (libraryScopeResolver, string) {
	if filepath.Base(modelDir) == "bazel-model" {
		return nil, ""
	}
	root, ok := gradlemodel.ModelDirRoot(modelDir)
	if !ok {
		return nil, ""
	}
	// A dynamic or SNAPSHOT version re-resolves with no input change, so a stamp cannot pin the classpaths.
	stamp := handle.stamp()
	if !stamp.Current || stamp.Unpinned != "" {
		return nil, ""
	}
	fingerprint := handle.identity()
	if fingerprint == "" || fingerprint == "unreadable" {
		return nil, ""
	}
	includes := settingsIncludesBuilds(root)
	// Build logic that declares a resource directory may give any project any other project's resources.
	sharedRes := stamp.SharedResources != ""
	fingerprint += "|stamp=" + gradlemodel.ReadInputsKey(modelDir) + "|includes=" + strconv.FormatBool(includes) +
		"|sharedres=" + strconv.FormatBool(sharedRes)
	var mu sync.Mutex
	bySets := map[string]api.LibraryScope{}
	spellings := map[string][]string{}
	spell := func(dir string) []string {
		if out, ok := spellings[dir]; ok {
			return out
		}
		out := dirSpellings(dir)
		spellings[dir] = out
		return out
	}
	scopeOf := func(view *modelView, project *gradlemodel.Project, sets []*gradlemodel.SourceSet) api.LibraryScope {
		names := make([]string, 0, len(sets)+1)
		names = append(names, project.Path)
		for _, set := range sets {
			names = append(names, set.Name+"\x00"+set.Kind+"\x00"+set.Variant)
		}
		key := strings.Join(names, "\x01")
		mu.Lock()
		defer mu.Unlock()
		if scope, ok := bySets[key]; ok {
			return scope
		}
		scope := classpathLibraryScope(sets)
		covered, reached := projectDepClosure(view, sets)
		// A build that includes another build may substitute a library with a project whose jars no classpath lists.
		scope.Partial = includes || !covered
		// A script of the file's project, of a project it reaches or of the root that declares a library the classpath
		// lacks means the model may be older than the scripts.
		scope.ModuleDirs = map[string]bool{}
		dirs := []string{project.Dir, root}
		for _, p := range reached {
			dirs = append(dirs, p.Dir)
		}
		for _, dir := range dirs {
			for _, spelling := range spell(dir) {
				scope.ModuleDirs[spelling] = true
			}
		}
		bySets[key] = scope
		return scope
	}
	var byPath sync.Map
	resolve := func(path string) (api.LibraryScope, bool) {
		if cached, ok := byPath.Load(path); ok {
			e := cached.(libraryScopeEntry)
			return e.scope, e.ok
		}
		var e libraryScopeEntry
		if view := handle.view(); view != nil {
			abs := absCleanPath(path)
			project := view.projects[view.index.ProjectOf(abs)]
			// A source file that more than one project compiles is judged by each of their classpaths.
			if sets := project.SourceSetsFor(abs); len(sets) > 0 && !view.sharedRoot(abs) {
				// Files compiled by the same source sets share one scope.
				e = libraryScopeEntry{scope: scopeOf(view, project, sets), ok: true}
				if !view.underSourceRoot(abs) {
					if sharedRes {
						e = libraryScopeEntry{}
					} else {
						e = resourceScope(view, project, abs, e.scope, scopeOf)
					}
				}
			}
		}
		byPath.Store(path, e)
		return e.scope, e.ok
	}
	return resolve, fingerprint
}

// resourceScope is the scope of a resource or manifest file of owner: owner's scope, joined with the main source sets'
// scope of every other project whose build script declares a resource directory that holds the file, as each of
// those projects merges it. A project that declares a resource directory this cannot read leaves the file to the
// project-wide view.
func resourceScope(view *modelView, owner *gradlemodel.Project, path string, own api.LibraryScope,
	scopeOf func(*modelView, *gradlemodel.Project, []*gradlemodel.SourceSet) api.LibraryScope) libraryScopeEntry {
	sharers, ok := view.resourceSharers(path, owner.Path)
	if !ok {
		return libraryScopeEntry{}
	}
	scope := own
	for _, p := range sharers {
		var sets []*gradlemodel.SourceSet
		for i := range p.SourceSets {
			if p.SourceSets[i].Kind == "main" {
				sets = append(sets, &p.SourceSets[i])
			}
		}
		if len(sets) == 0 {
			return libraryScopeEntry{}
		}
		scope = unionLibraryScope(scope, scopeOf(view, p, sets))
	}
	return libraryScopeEntry{scope: scope, ok: true}
}

// unionLibraryScope is the scope of a file that both a and b compile: a library is on it when it is on either.
func unionLibraryScope(a, b api.LibraryScope) api.LibraryScope {
	out := api.LibraryScope{
		Coordinates: map[string]bool{}, Names: map[string]bool{}, ModuleDirs: map[string]bool{},
		Stems:   append(slices.Clone(a.Stems), b.Stems...),
		Partial: a.Partial || b.Partial,
	}
	for _, s := range []api.LibraryScope{a, b} {
		for k := range s.Coordinates {
			out.Coordinates[k] = true
		}
		for k := range s.Names {
			out.Names[k] = true
		}
		for k := range s.ModuleDirs {
			out.ModuleDirs[k] = true
		}
	}
	return out
}

// settingsIncludesBuilds reports whether a settings script of the build at root may include another build whose
// projects or plugins the scope cannot see: one has an includeBuild outside pluginManagement, a pluginManagement
// includeBuild of a build the stamp does not cover, or cannot be read or parsed, or there is none.
func settingsIncludesBuilds(root string) bool {
	found := false
	for _, name := range []string{"settings.gradle.kts", "settings.gradle"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		switch {
		case err == nil:
			if scriptIncludesBuilds(root, string(data)) {
				return true
			}
			found = true
		case !os.IsNotExist(err):
			return true
		}
	}
	return !found
}

// scriptIncludesBuilds reports whether a settings script of the build at root names includeBuild outside a
// pluginManagement block, or inside one with a target pluginBuildCovered rejects, or whether its braces do not
// balance. Comments and string contents do not count.
func scriptIncludesBuilds(root, script string) bool {
	code, ok := settingsCode(script)
	if !ok {
		return true
	}
	// settingsCode keeps every offset, so a block found in code is at the same place in script.
	var blocks [][2]int
	for from := 0; ; {
		at := strings.Index(code[from:], "pluginManagement")
		if at < 0 {
			break
		}
		at += from
		open := at + len("pluginManagement")
		for open < len(code) && strings.ContainsRune(" \t\r\n", rune(code[open])) {
			open++
		}
		if open >= len(code) || code[open] != '{' {
			return true
		}
		depth, end := 0, -1
		for i := open; i < len(code); i++ {
			if code[i] == '{' {
				depth++
			} else if code[i] == '}' {
				depth--
				if depth == 0 {
					end = i
					break
				}
			}
		}
		if end < 0 {
			return true
		}
		blocks = append(blocks, [2]int{open, end})
		from = end + 1
	}
	for from := 0; ; {
		at := strings.Index(code[from:], "includeBuild")
		if at < 0 {
			return false
		}
		at += from
		from = at + len("includeBuild")
		inPlugins := slices.ContainsFunc(blocks, func(b [2]int) bool { return at > b[0] && at < b[1] })
		if !inPlugins || !pluginBuildCovered(root, script[from:]) {
			return true
		}
	}
}

// pluginBuildCovered reports whether the text after a pluginManagement includeBuild names, as a plain string, a build
// whose sources gradlemodel.InputsKey hashes: buildSrc or build-logic at the root, or a directory under the root with
// its own settings script. A build outside the root, or one named by an expression, may change without the stamp.
func pluginBuildCovered(root, rest string) bool {
	rest = strings.TrimLeft(rest, " \t")
	paren := strings.HasPrefix(rest, "(")
	if paren {
		rest = strings.TrimLeft(rest[1:], " \t\r\n")
	}
	if rest == "" || (rest[0] != '"' && rest[0] != '\'') {
		return false
	}
	end := strings.IndexByte(rest[1:], rest[0])
	if end < 0 {
		return false
	}
	target := rest[1 : end+1]
	if target == "" || strings.ContainsAny(target, "$\\\n") {
		return false
	}
	if after := strings.TrimLeft(rest[end+2:], " \t\r\n"); paren && !strings.HasPrefix(after, ")") {
		return false
	}
	dir := filepath.Clean(filepath.Join(root, filepath.FromSlash(target)))
	if filepath.IsAbs(target) {
		dir = filepath.Clean(target)
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	if rel == "buildSrc" || rel == "build-logic" {
		return true
	}
	for _, name := range []string{"settings.gradle.kts", "settings.gradle"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// settingsCode returns script with comments blanked and string contents replaced, keeping every byte offset and
// newline, and whether its braces balance.
func settingsCode(script string) (string, bool) {
	code := []byte(script)
	blank := func(from, to int, fill byte) {
		for k := from; k < to; k++ {
			if code[k] != '\n' {
				code[k] = fill
			}
		}
	}
	depth := 0
	for i := 0; i < len(script); {
		switch {
		case strings.HasPrefix(script[i:], "//"):
			end := len(script)
			if nl := strings.IndexByte(script[i:], '\n'); nl >= 0 {
				end = i + nl
			}
			blank(i, end, ' ')
			i = end
		case strings.HasPrefix(script[i:], "/*"):
			end := strings.Index(script[i+2:], "*/")
			if end < 0 {
				return "", false
			}
			blank(i, i+end+4, ' ')
			i += end + 4
		case strings.HasPrefix(script[i:], `"""`), strings.HasPrefix(script[i:], "'''"):
			end := strings.Index(script[i+3:], script[i:i+3])
			if end < 0 {
				return "", false
			}
			blank(i+3, i+3+end, '_')
			i += end + 6
		case script[i] == '"' || script[i] == '\'':
			j := quotedEnd(script, i)
			if j < 0 {
				return "", false
			}
			blank(i+1, j, '_')
			i = j + 1
		default:
			switch script[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth < 0 {
					return "", false
				}
			}
			i++
		}
	}
	return string(code), depth == 0
}

// quotedEnd returns the index of the quote that closes the one-line string literal opening at script[i], or -1.
func quotedEnd(script string, i int) int {
	quote, j := script[i], i+1
	for j < len(script) && script[j] != quote && script[j] != '\n' {
		if script[j] == '\\' {
			j++
		}
		j++
	}
	if j >= len(script) || script[j] != quote {
		return -1
	}
	return j
}

// classpathLibraryScope reads the libraries on the union of the source sets' resolved classpaths. A Kotlin
// Multiplatform platform artifact (navigation-runtime-android) also counts as its library (navigation-runtime).
func classpathLibraryScope(sets []*gradlemodel.SourceSet) api.LibraryScope {
	scope := api.LibraryScope{Coordinates: map[string]bool{}, Names: map[string]bool{}}
	for _, set := range sets {
		for _, jar := range set.ClasspathEntries {
			artifact := gradlemodel.ArtifactOf(jar)
			for _, coord := range artifact.Coordinates {
				scope.Coordinates[coord] = true
				if group, name, ok := strings.Cut(coord, ":"); ok {
					scope.Coordinates[group+":"+gradlemodel.PlatformArtifactBase(name)] = true
				}
			}
			if artifact.Name != "" {
				scope.Names[artifact.Name] = true
				scope.Names[gradlemodel.PlatformArtifactBase(artifact.Name)] = true
			}
			if artifact.Stem != "" {
				scope.Stems = append(scope.Stems, artifact.Stem)
			}
		}
	}
	return scope
}

// projectDepClosure returns the projects the source sets reach through their project dependencies and, through those
// projects' main source sets, theirs, and whether the model has a project for every one of them. The export leaves
// every project component out of a classpath, so a dependency on a project the model lacks, such as one from an
// included build that substitutes a library, may bring a library no classpath shows. The root path ":" counts as
// uncovered: an included build's root project has that path too.
func projectDepClosure(view *modelView, sets []*gradlemodel.SourceSet) (covered bool, reached []*gradlemodel.Project) {
	covered = true
	seen := map[string]bool{}
	queue := slices.Clone(sets)
	for len(queue) > 0 {
		set := queue[0]
		queue = queue[1:]
		for _, dep := range set.ProjectDeps {
			if seen[dep] {
				continue
			}
			seen[dep] = true
			project := view.projects[dep]
			if dep == ":" || project == nil {
				covered = false
				continue
			}
			reached = append(reached, project)
			for i := range project.SourceSets {
				if project.SourceSets[i].Kind == "main" {
					queue = append(queue, &project.SourceSets[i])
				}
			}
		}
	}
	return covered, reached
}

// dirSpellings returns dir and, when it differs, dir with its symlinks resolved, so a build script path spelled
// either way matches.
func dirSpellings(dir string) []string {
	dir = filepath.Clean(dir)
	out := []string{dir}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != dir {
		out = append(out, resolved)
	}
	return out
}

// absCleanPath spells path absolute and cleaned, as the Gradle model spells its directories.
func absCleanPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}
