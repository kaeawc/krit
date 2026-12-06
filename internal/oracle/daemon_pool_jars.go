package oracle

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/hashutil"
)

// A pooled custom-rule host keeps every classpath jar it compiled against open by path, in the compiler's jar file
// system, so a jar rewritten at the same path would still resolve to the old classes. The registry therefore keeps,
// beside the host's record, the content of each classpath path the host was sent (pooledJarsFileName). A run naming
// a path whose content has changed since retires the host; new paths and other path sets keep sharing it (#2140).

// hashJarFile, hashJarDir and writePooledJarsFile read classpath content and write the sidecar; tests replace them.
var (
	hashJarFile         = func(path string) (string, error) { return hashutil.Default().HashFile(path, nil) }
	hashJarDir          = hashutil.DirTreeHash
	writePooledJarsFile = func(path string, data []byte) error { return fsutil.WriteFileAtomicNoSync(path, data, 0o644) }
)

// pooledJarsFileName is the sidecar listing the classpath content a pooled host was sent.
func pooledJarsFileName(key string) string { return key + ".jars" }

// pooledJarsPath is pooledJarsFileName in the registry.
func pooledJarsPath(key string) (string, bool) {
	dir, err := daemonsDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(dir, pooledJarsFileName(key)), true
}

// pooledJars is the sidecar: the host's PID, so a record of an earlier host under the same key is ignored, and the
// content of each classpath path the host was sent.
type pooledJars struct {
	PID  int                 `json:"pid"`
	Jars map[string]jarStamp `json:"jars"`
}

// jarStamp is a classpath entry's content: its digest, plus the stat that stands in for it when Trusted (the stat was
// older than hashutil.RacyWindow, so a later write would show a new mtime). A directory's digest is its tree hash.
type jarStamp struct {
	Size    int64  `json:"size"`
	ModNano int64  `json:"mtime"`
	Inode   uint64 `json:"inode"`
	Trusted bool   `json:"trusted"`
	Digest  string `json:"digest"`
}

// stampJar reads path's content stamp; a missing or unreadable entry has a digest saying so.
func stampJar(path string) jarStamp {
	info, err := os.Stat(path)
	if err != nil {
		return jarStamp{Digest: "missing"}
	}
	stamp := jarStamp{Size: info.Size(), ModNano: info.ModTime().UnixNano(), Inode: fileInode(info)}
	if info.IsDir() {
		hx, err := hashJarDir(path)
		if err != nil {
			hx = "unreadable"
		}
		stamp.Digest = "dir:" + hx
		return stamp
	}
	stamp.Trusted = hashutil.StatTrustedNow(info)
	hx, err := hashJarFile(path)
	if err != nil {
		hx = "unreadable"
	}
	stamp.Digest = hx
	return stamp
}

// sameStat reports whether path's stat still matches a trusted stamp, which proves the content without reading it.
func (s jarStamp) sameStat(path string) bool {
	if !s.Trusted {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() == s.Size && info.ModTime().UnixNano() == s.ModNano &&
		fileInode(info) == s.Inode
}

// readPooledJars reads the sidecar of the host pid registered under key; another host's or a torn one reads empty.
func readPooledJars(key string, pid int) pooledJars {
	empty := pooledJars{PID: pid, Jars: map[string]jarStamp{}}
	path, ok := pooledJarsPath(key)
	if !ok || pid <= 0 {
		return empty
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return empty
	}
	var rec pooledJars
	if json.Unmarshal(data, &rec) != nil || rec.PID != pid || rec.Jars == nil {
		return empty
	}
	return rec
}

// pooledHostJarsRewritten reports whether a classpath path the host pid (registered under key) was sent before now
// has other content. Paths the host was never sent do not count. It returns the stamps it read, so the run's record
// (recordPooledHostJars) does not read the same content again.
func pooledHostJarsRewritten(key string, pid int, classpath []string, verbose bool) (bool, map[string]jarStamp) {
	rec := readPooledJars(key, pid)
	read := map[string]jarStamp{}
	for _, path := range AbsolutePaths(classpath) {
		was, ok := rec.Jars[path]
		if !ok || was.sameStat(path) {
			continue
		}
		now := stampJar(path)
		read[path] = now
		if now.Digest != was.Digest {
			if verbose {
				reporter().Verbosef("verbose: classpath entry %s changed since pooled host PID %d loaded it; retiring the host\n", path, pid)
			}
			return true, read
		}
	}
	return false, read
}

// recordPooledHostJars adds classpath's content to the sidecar of the host pid registered under key. An entry whose
// stat is already trusted is kept as is, so a stable classpath is not read again, and an entry in read (stamps this
// run already took) is not read twice. It fails only when the sidecar needed a write that failed.
func recordPooledHostJars(key string, pid int, classpath []string, read map[string]jarStamp) error {
	path, ok := pooledJarsPath(key)
	if !ok || pid <= 0 || len(classpath) == 0 {
		return nil
	}
	rec := readPooledJars(key, pid)
	changed := false
	for _, entry := range AbsolutePaths(classpath) {
		if was, ok := rec.Jars[entry]; ok && was.sameStat(entry) {
			continue
		}
		stamp, ok := read[entry]
		if !ok {
			stamp = stampJar(entry)
		}
		rec.Jars[entry] = stamp
		changed = true
	}
	if !changed {
		return nil
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return writePooledJarsFile(path, data)
}
