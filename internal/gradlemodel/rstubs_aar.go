package gradlemodel

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/android/rstub"
)

// aarLibrary is an Android library on a classpath whose R class krit synthesizes from its R.txt.
type aarLibrary struct {
	// dir is the exploded AAR: Gradle's transform output holding jars/classes.jar, R.txt and
	// AndroidManifest.xml.
	dir       string
	namespace string
	// fingerprint hashes the namespace and R.txt's contents.
	fingerprint string
	symbols     *rstub.Symbols
}

// aarRead is one read of an exploded AAR. ok is false when it holds no R class krit can stub.
type aarRead struct {
	stamp string
	read  time.Time
	lib   aarLibrary
	ok    bool
}

var (
	// aarMemo maps an exploded AAR directory to its last read (guarded by stubMu).
	aarMemo = map[string]aarRead{}
	// aarNow is time.Now, replaced by tests.
	aarNow = time.Now
)

// aarDirOf is the exploded AAR a classpath entry belongs to: the directory holding the jars/
// directory that holds the entry (jars/classes.jar, or jars/libs/<name>.jar), with an R.txt beside
// it. AGP's android-classes-jar view of an external AAR lists such a jar, extracted by
// ExtractAarTransform; the AAR's classes.jar has no R class, which AGP compiles into the consumer's
// R jar from the R.txt. "" for any other entry.
func aarDirOf(entry string) string {
	dir := filepath.Dir(entry)
	if filepath.Base(dir) == "libs" {
		dir = filepath.Dir(dir)
	}
	if filepath.Base(dir) != "jars" {
		return ""
	}
	dir = filepath.Dir(dir)
	if info, err := os.Stat(filepath.Join(dir, "R.txt")); err != nil || info.IsDir() {
		return ""
	}
	return dir
}

// aarStamp identifies the R.txt and manifest of an exploded AAR by size and modification time.
// Gradle never rewrites a transform's output in place, so a stamp that matches a read made after
// both files' mtimes stands for the same contents.
func aarStamp(dir string) (string, time.Time) {
	stamp := ""
	var newest time.Time
	for _, name := range []string{"R.txt", "AndroidManifest.xml"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			stamp += name + "\x00-\x00"
			continue
		}
		stamp += fmt.Sprintf("%s\x00%d\x00%d\x00", name, info.Size(), info.ModTime().UnixNano())
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return stamp, newest
}

// library reads the exploded AAR at dir once per process while its files are unchanged. ok is
// false when it has no R.txt, its manifest names no valid package, or R.txt declares nothing.
func library(dir string) (aarLibrary, bool) {
	stamp, newest := aarStamp(dir)
	stubMu.Lock()
	cached, hit := aarMemo[dir]
	stubMu.Unlock()
	// A write in the second of the last read can keep size and mtime, so such a read is redone.
	if hit && cached.stamp == stamp && newest.Before(cached.read.Truncate(time.Second)) {
		return cached.lib, cached.ok
	}
	entry := aarRead{stamp: stamp, read: aarNow()}
	entry.lib, entry.ok = readLibrary(dir)
	stubMu.Lock()
	aarMemo[dir] = entry
	stubMu.Unlock()
	return entry.lib, entry.ok
}

func readLibrary(dir string) (aarLibrary, bool) {
	data, err := os.ReadFile(filepath.Join(dir, "R.txt"))
	if err != nil {
		return aarLibrary{}, false
	}
	manifest, err := android.ParseManifest(filepath.Join(dir, "AndroidManifest.xml"))
	if err != nil || manifest == nil || !rstub.ValidNamespace(manifest.Package) {
		return aarLibrary{}, false
	}
	symbols := rstub.ParseRTxt(data)
	if symbols.Empty() {
		return aarLibrary{}, false
	}
	h := sha256.New()
	fmt.Fprintf(h, "aar\x00%s\x00", manifest.Package)
	h.Write(data)
	return aarLibrary{dir: dir, namespace: manifest.Package, fingerprint: hex.EncodeToString(h.Sum(nil)), symbols: symbols}, true
}

// libraries are the Android libraries on the classpath of the given source sets, in classpath
// order, once each.
func (pass *stubPass) libraries(sets ...*SourceSet) []aarLibrary {
	var out []aarLibrary
	seen := map[string]bool{}
	for _, set := range sets {
		for _, entry := range set.ClasspathEntries {
			dir := aarDirOf(entry)
			if dir == "" || seen[dir] {
				continue
			}
			seen[dir] = true
			if lib, ok := library(dir); ok {
				out = append(out, lib)
			}
		}
	}
	return out
}

// mainLibraries are the Android libraries on the classpath of the project's main source sets.
func (pass *stubPass) mainLibraries(p *Project) []aarLibrary {
	var sets []*SourceSet
	for i := range p.SourceSets {
		if kind := p.SourceSets[i].Kind; kind == "main" || kind == "" {
			sets = append(sets, &p.SourceSets[i])
		}
	}
	return pass.libraries(sets...)
}

// libraryStub writes the R class of an Android library from its R.txt, once per pass, and returns
// its source root. Its only error is that there is no krit home to write under; a failed write
// is a warning and returns "".
func (pass *stubPass) libraryStub(lib aarLibrary) (string, error) {
	if dir, ok := pass.libStubOf[lib.dir]; ok {
		return dir, nil
	}
	key := rstub.ModuleKey(lib.dir, "aar")
	dir := cachedStubDir(key, lib.fingerprint)
	if dir == "" {
		if pass.root == "" {
			root, err := rstub.Root()
			if err != nil {
				return "", err
			}
			pass.root = root
		}
		var err error
		if dir, err = rstub.Write(pass.root, key, lib.namespace, rstub.JavaSource(lib.namespace, lib.symbols)); err != nil {
			pass.notes.Warnings = append(pass.notes.Warnings, fmt.Sprintf("library %s: R stub: %v", lib.dir, err))
			pass.libStubOf[lib.dir] = ""
			return "", nil
		}
		pass.wrote = true
		storeStub(key, stubEntry{fingerprint: lib.fingerprint, dir: dir})
	}
	pass.libStubOf[lib.dir] = dir
	pass.model.RStubs = append(pass.model.RStubs, RStub{Library: lib.dir, Namespace: lib.namespace, Dir: dir})
	return dir, nil
}

// synthesizeLibraries writes the R classes of the Android libraries on the classpath of each
// source set in scope whose R jar is missing, and records them for attach (#2131). A built R jar
// holds them already. A library whose package is the namespace of a project stub the set gets is
// left out: the project's R class wins. Its only error is that there is no krit home to write
// under.
func (pass *stubPass) synthesizeLibraries() error {
	taken := map[string]bool{}
	for _, stub := range pass.model.RStubs {
		taken[stub.Namespace] = true
	}
	for i := range pass.model.Projects {
		project := &pass.model.Projects[i]
		if !pass.scope[project.Path] {
			continue
		}
		perSet := pass.missing[project.Path]
		for j := range project.SourceSets {
			set := &project.SourceSets[j]
			if j >= len(perSet) || len(perSet[j]) == 0 {
				continue
			}
			for _, lib := range pass.libraries(set) {
				if taken[lib.namespace] {
					continue
				}
				dir, err := pass.libraryStub(lib)
				if err != nil {
					return err
				}
				if dir != "" {
					pass.libDirs[set] = append(pass.libDirs[set], dir)
				}
			}
		}
	}
	return nil
}
