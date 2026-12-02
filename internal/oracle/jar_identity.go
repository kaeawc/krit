package oracle

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/kaeawc/krit/internal/buildid"
	"github.com/kaeawc/krit/internal/hashutil"
)

// JarIdentity identifies the jar artifact currently at jarPath by its content, so a rebuild to the same bytes
// (a fresh mtime) keeps the daemon registry keys, and with them the running oracle and FIR daemon JVMs (#1773).
// buildid.JarToken memoizes the content hash across processes, so a call costs a stat once the jar was hashed. A
// jar that cannot be read is identified by its size and mtime, as before.
func JarIdentity(jarPath string) string {
	info, err := os.Stat(jarPath)
	if err != nil {
		return "missing"
	}
	if token := buildid.JarToken(jarPath); len(token) >= 8 && token != "missing" && token != "unknown" {
		return token[:8]
	}
	return hashutil.HashHex([]byte(fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())))[:8]
}

// JarPathTag distinguishes jars with the same filename in different installs.
func JarPathTag(jarPath string) string {
	path, err := filepath.Abs(jarPath)
	if err != nil {
		path = jarPath
	}
	return hashutil.HashHex([]byte(filepath.Clean(path)))[:8]
}
