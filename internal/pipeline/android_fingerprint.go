package pipeline

import (
	"encoding/hex"
	"hash"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/hashutil"
)

type resDirFingerprints struct {
	values map[string]string
	cache  *resDirFingerprintCache
	// groups are the run's res directory groups; nil computes a directory's module (android.ModuleResDirs) per call.
	groups *resDirGroupIndex
}

func (fps *resDirFingerprints) fingerprint(resDir string) string {
	if fps == nil {
		var tmp resDirFingerprints
		return tmp.fingerprint(resDir)
	}
	if fps.values == nil {
		fps.values = make(map[string]string)
	}
	if fp, ok := fps.values[resDir]; ok {
		return fp
	}
	fp := fps.dirFingerprint(resDir)
	members := fps.groups.membersOf(resDir)
	// The resource rules check resDir together with the rest of its module's res directories (other source sets,
	// res.srcDirs), so a change in any of them must invalidate findings cached under this resDir (#2186).
	if len(members) > 1 {
		h := hashutil.Hasher().New()
		h.Write([]byte(fp))
		for _, dir := range members {
			if dir == resDir {
				continue
			}
			rel, err := filepath.Rel(resDir, dir)
			if err != nil {
				rel = dir
			}
			h.Write([]byte{0})
			h.Write([]byte(filepath.ToSlash(rel)))
			h.Write([]byte{0})
			h.Write([]byte(fps.dirFingerprint(dir)))
		}
		fp = hex.EncodeToString(h.Sum(nil))
	}
	// UnsafeNativeCodeLocation also reads the files directly inside the assets folders of every member's source set.
	if assets := groupAssetsFingerprint(resDir, members); assets != "" {
		h := hashutil.Hasher().New()
		h.Write([]byte(fp))
		h.Write([]byte("\x00assets\x00"))
		h.Write([]byte(assets))
		fp = hex.EncodeToString(h.Sum(nil))
	}
	// Wear resource checks (WearBackNavigation, WearPasswordInput) decide from the manifest beside each member, or its
	// module's main one, whether the res directory belongs to a Wear app, so adding or removing the watch feature in
	// any of them, src/debug/AndroidManifest.xml included, must invalidate them too.
	if manifests := groupManifestFingerprint(resDir, members); manifests != "" {
		h := hashutil.Hasher().New()
		h.Write([]byte(fp))
		h.Write([]byte("\x00manifest\x00"))
		h.Write([]byte(manifests))
		fp = hex.EncodeToString(h.Sum(nil))
	}
	// Build scripts and version catalogs are not part of it: the resource rules that read them declare what they read
	// (rules.ResourceBuildInfoReader), and the resource keys fold that in only when such a rule is active (#1883).
	fps.values[resDir] = fp
	return fp
}

// groupManifestFingerprint is resDirManifestFingerprint of resDir and of every other member, or "" when none has a
// manifest. With resDir alone it is resDirManifestFingerprint(resDir).
func groupManifestFingerprint(resDir string, members []string) string {
	return groupSideFingerprint(resDir, members, resDirManifestFingerprint)
}

// groupAssetsFingerprint is resDirAssetsFingerprint of resDir and of every other member whose assets folders differ
// from resDir's (a res.srcDirs directory at the module root reads <module>/assets), or "" when none holds an ELF
// binary. With resDir alone it is resDirAssetsFingerprint(resDir).
func groupAssetsFingerprint(resDir string, members []string) string {
	seen := map[string]bool{strings.Join(android.SourceSetAssetDirs(resDir), "\x00"): true}
	return groupSideFingerprint(resDir, members, func(dir string) string {
		if dir != resDir {
			key := strings.Join(android.SourceSetAssetDirs(dir), "\x00")
			if seen[key] {
				return ""
			}
			seen[key] = true
		}
		return resDirAssetsFingerprint(dir)
	})
}

// groupSideFingerprint folds part(dir) of resDir and of each other member into one fingerprint, or "" when every part
// is "". With no other non-empty part it is part(resDir), so a directory without members keeps its key.
func groupSideFingerprint(resDir string, members []string, part func(string) string) string {
	own := part(resDir)
	var h hash.Hash
	for _, dir := range members {
		if dir == resDir {
			continue
		}
		p := part(dir)
		if p == "" {
			continue
		}
		if h == nil {
			h = hashutil.Hasher().New()
			h.Write([]byte(own))
		}
		rel, err := filepath.Rel(resDir, dir)
		if err != nil {
			rel = dir
		}
		h.Write([]byte{0})
		h.Write([]byte(filepath.ToSlash(rel)))
		h.Write([]byte{0})
		h.Write([]byte(p))
	}
	if h == nil {
		return own
	}
	return hex.EncodeToString(h.Sum(nil))
}

// resDirManifestFingerprint fingerprints the manifests a resource check reads for resDir: the AndroidManifest.xml of
// its source set and the module's main one, or returns "" when neither exists.
func resDirManifestFingerprint(resDir string) string {
	sourceSet := filepath.Dir(resDir)
	paths := []string{filepath.Join(sourceSet, "AndroidManifest.xml")}
	if filepath.Base(filepath.Dir(sourceSet)) == "src" && filepath.Base(sourceSet) != "main" {
		paths = append(paths, filepath.Join(filepath.Dir(sourceSet), "main", "AndroidManifest.xml"))
	}
	h := hashutil.Hasher().New()
	memo := hashutil.Default()
	found := false
	for _, path := range paths {
		hx, err := memo.HashFile(path, nil)
		if err != nil {
			continue
		}
		h.Write([]byte(path))
		h.Write([]byte{0})
		h.Write([]byte(hx))
		h.Write([]byte{0})
		found = true
	}
	if !found {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// resDirAssetsFingerprint fingerprints what UnsafeNativeCodeLocation reads from the assets folders of resDir (every
// source set's, see android.SourceSetAssetDirs): the names of the entries directly inside them that are ELF binaries,
// decided by android.IsELFFile exactly as the rule decides (following symlinks, reading the 4-byte header). Other
// content does not affect the findings, so it is not hashed; a large model or media asset costs one 4-byte read per
// run instead of a full hash. Returns "" when no asset folder holds an ELF binary.
func resDirAssetsFingerprint(resDir string) string {
	h := hashutil.Hasher().New()
	found := false
	for _, dir := range android.SourceSetAssetDirs(resDir) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		set := filepath.Base(filepath.Dir(dir))
		for _, e := range entries {
			if !android.IsELFFile(filepath.Join(dir, e.Name())) {
				continue
			}
			h.Write([]byte(set))
			h.Write([]byte{0})
			h.Write([]byte(e.Name()))
			h.Write([]byte{0})
			found = true
		}
	}
	if !found {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// dirFingerprint fingerprints the content of one directory, reusing the persistent cache when present.
func (fps *resDirFingerprints) dirFingerprint(dir string) string {
	if fps.cache != nil {
		return fps.cache.fingerprint(dir)
	}
	return resDirContentFingerprint(dir)
}

func newResDirFingerprints(cacheDir string, capacity int) resDirFingerprints {
	return resDirFingerprints{
		values: make(map[string]string, capacity),
		cache:  newResDirFingerprintCache(cacheDir),
	}
}

// newResDirFingerprints returns the run's res-dir fingerprints, which key each directory on its group
// (resDirGroupsOf).
func (in AndroidInput) newResDirFingerprints() resDirFingerprints {
	fps := newResDirFingerprints(in.CacheDir, len(in.Project.ResDirs))
	fps.groups = resDirGroupsOf(in.Project.ResDirs)
	return fps
}

// resDirContentFingerprint computes a stable fingerprint of a resource
// directory's content. It walks every regular file under resDir,
// sorts paths, and hashes (relPath, contentHash) for each. Reads land
// in hashutil.Default()'s memo so subsequent calls with the same
// (size, mtime) tuples are free.
//
// A walk error is folded into the fingerprint as a sentinel so a
// transient I/O failure produces a different (cache-missing) FP rather
// than silently matching a successful read.
func resDirContentFingerprint(resDir string) string {
	h := hashutil.Hasher().New()
	memo := hashutil.Default()
	var paths []string
	walkErr := filepath.WalkDir(resDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			// Continue walking; record the error contribution
			// after we've sorted the rest.
			return nil //nolint:nilerr // intentional: walk errors are folded into the fingerprint sentinel
		}
		if d.IsDir() {
			return nil
		}
		paths = append(paths, p)
		return nil
	})
	sort.Strings(paths)
	for _, p := range paths {
		hx, err := memo.HashFile(p, nil)
		rel, _ := filepath.Rel(resDir, p)
		h.Write([]byte(rel))
		h.Write([]byte{0})
		if err != nil {
			h.Write([]byte("\x00err\x00"))
			continue
		}
		h.Write([]byte(hx))
		h.Write([]byte{0})
	}
	if walkErr != nil {
		h.Write([]byte("\x00walk-err\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// iconInputFingerprint covers everything the icon index reads: the res directory and the manifest beside it.
func iconInputFingerprint(resDir string) string {
	return resDirContentFingerprint(resDir) + "\x00" + iconManifestFingerprint(resDir)
}

// iconManifestFingerprint hashes the manifest the icon index reads for a res directory, which assigns
// launcher and round icons and sets minSdk.
func iconManifestFingerprint(resDir string) string {
	if hx, err := hashutil.Default().HashFile(android.IconManifestPath(resDir), nil); err == nil {
		return hx
	}
	return "no-manifest"
}

// mergedResourceIndexFingerprint composes per-resDir content fingerprints
// into one stable hex digest. Sorting the dirs first makes the result
// order-independent; including each dir's path prevents two identical-content
// dirs at different paths from colliding.
func mergedResourceIndexFingerprint(resDirs []string) string {
	return mergedResourceIndexFingerprintWith(resDirs, &resDirFingerprints{groups: resDirGroupsOf(resDirs)})
}

func mergedResourceIndexFingerprintWith(resDirs []string, fps *resDirFingerprints) string {
	h := hashutil.Hasher().New()
	sorted := append([]string(nil), resDirs...)
	sort.Strings(sorted)
	for _, dir := range sorted {
		fp := fps.fingerprint(dir)
		h.Write([]byte(dir))
		h.Write([]byte{0})
		h.Write([]byte(fp))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
