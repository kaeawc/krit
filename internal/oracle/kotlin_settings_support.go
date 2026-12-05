package oracle

import (
	"archive/zip"
	"fmt"
	"os"
	"sync"

	"github.com/kaeawc/krit/internal/gradlemodel"
)

// kotlinSettingsClass is the entry only a krit-fir jar built with Kotlin
// compiler settings support contains. A jar without it (an older KRIT_FIR_JAR
// override, or a stale cached jar) rejects `--kotlin-arg` as an unknown
// argument and would fail to start, which disables the oracle entirely; krit
// instead leaves the flags off and says so.
const kotlinSettingsClass = "dev/jasonpearson/krit/fir/runner/KotlinCompilerSettings.class"

// compilerPluginsClass is the entry only a krit-fir jar that understands
// `--compiler-plugin` contains.
const compilerPluginsClass = "dev/jasonpearson/krit/fir/runner/CompilerPlugins.class"

// friendPathsClass is the entry only a krit-fir jar that understands
// `--friend-path` contains (#2199).
const friendPathsClass = "dev/jasonpearson/krit/fir/runner/FriendPathsFlag.class"

type jarSupportKey struct {
	path  string
	size  int64
	mtime int64
}

// jarSupport is what a helper jar understands, read once per jar identity.
type jarSupport struct {
	kotlinSettings  bool
	compilerPlugins bool
	friendPaths     bool
}

var (
	jarSupportMu    sync.Mutex
	jarSupportCache = map[jarSupportKey]jarSupport{}
	jarSupportWarn  sync.Map
)

// inspectJar reads which flags jarPath understands. A jar that cannot be
// inspected (missing, not a zip) is assumed to understand all of them: the
// launch then fails for its own reason rather than being silently downgraded.
func inspectJar(jarPath string) jarSupport {
	all := jarSupport{kotlinSettings: true, compilerPlugins: true, friendPaths: true}
	info, err := os.Stat(jarPath)
	if err != nil {
		return all
	}
	key := jarSupportKey{jarPath, info.Size(), info.ModTime().UnixNano()}
	jarSupportMu.Lock()
	defer jarSupportMu.Unlock()
	if v, ok := jarSupportCache[key]; ok {
		return v
	}
	support := all
	if zr, err := zip.OpenReader(jarPath); err == nil {
		support = jarSupport{}
		for _, f := range zr.File {
			support.kotlinSettings = support.kotlinSettings || f.Name == kotlinSettingsClass
			support.compilerPlugins = support.compilerPlugins || f.Name == compilerPluginsClass
			support.friendPaths = support.friendPaths || f.Name == friendPathsClass
		}
		_ = zr.Close()
	}
	jarSupportCache[key] = support
	return support
}

// JarSupportsKotlinSettings reports whether jarPath understands `--kotlin-arg`.
// A jar that cannot be inspected (missing, not a zip) is assumed to support
// it: the launch then fails for its own reason rather than being silently
// downgraded here.
func JarSupportsKotlinSettings(jarPath string) bool { return inspectJar(jarPath).kotlinSettings }

// JarSupportsCompilerPlugins reports whether jarPath understands
// `--compiler-plugin` / `--compiler-plugin-option` (a current krit-fir jar).
func JarSupportsCompilerPlugins(jarPath string) bool { return inspectJar(jarPath).compilerPlugins }

// JarSupportsFriendPaths reports whether jarPath understands `--friend-path`.
func JarSupportsFriendPaths(jarPath string) bool { return inspectJar(jarPath).friendPaths }

// KotlinLaunchArgs returns the `--kotlin-arg` flag pairs that launch jarPath
// under kt, followed by kt's compiler plugins as `--compiler-plugin` /
// `--compiler-plugin-option` pairs and its friend jars as `--friend-path`
// pairs; nil when kt is empty.
// For a jar that predates the Kotlin settings flags it returns nil and warns
// once on stderr: the oracle then runs under the embedded compiler's defaults
// for that jar, which the warning states, rather than the launch failing on an
// unknown argument. A jar that predates plugin support gets the settings
// without the plugins, with a warning, and one that predates friend paths
// gets everything else.
func KotlinLaunchArgs(jarPath string, kt gradlemodel.KotlinSettings) []string {
	args := kt.CompilerArgs()
	if len(args) == 0 && kt.Plugins.IsZero() && len(kt.FriendPaths) == 0 {
		return nil
	}
	support := inspectJar(jarPath)
	if !support.kotlinSettings {
		if _, warned := jarSupportWarn.LoadOrStore(jarPath, true); !warned {
			fmt.Fprintf(os.Stderr, "warning: %s predates Kotlin compiler settings support; analyzing under the embedded compiler defaults instead of %s (rebuild or update the jar)\n", jarPath, kt.Describe())
		}
		return nil
	}
	out := make([]string, 0, 2*(len(args)+len(kt.Plugins.Classpath)+len(kt.Plugins.Options)+len(kt.FriendPaths)))
	for _, arg := range args {
		out = append(out, "--kotlin-arg", arg)
	}
	out = appendPluginLaunchArgs(out, jarPath, kt.Plugins, support)
	return appendFriendLaunchArgs(out, jarPath, kt.FriendPaths, support)
}

func appendPluginLaunchArgs(out []string, jarPath string, plugins gradlemodel.CompilerPlugins, support jarSupport) []string {
	if plugins.IsZero() {
		return out
	}
	if !support.compilerPlugins {
		if _, warned := jarSupportWarn.LoadOrStore(jarPath+"#plugins", true); !warned {
			fmt.Fprintf(os.Stderr, "warning: %s predates compiler plugin support; analyzing without the project's compiler plugins (%s) (rebuild or update the jar)\n", jarPath, plugins.Describe())
		}
		return out
	}
	for _, jar := range plugins.Classpath {
		out = append(out, "--compiler-plugin", AbsolutePath(jar))
	}
	for _, option := range plugins.Options {
		out = append(out, "--compiler-plugin-option", option)
	}
	// A jar that predates plain twins ignores the flag and analyzes as before.
	for _, jar := range plugins.PlainTwins {
		out = append(out, "--compiler-plugin-plain", AbsolutePath(jar))
	}
	return out
}

// appendFriendLaunchArgs adds the friend jars, absolute because a daemon runs
// in its own directory. They are the same list FIR check requests carry.
func appendFriendLaunchArgs(out []string, jarPath string, friends []string, support jarSupport) []string {
	if len(friends) == 0 {
		return out
	}
	if !support.friendPaths {
		if _, warned := jarSupportWarn.LoadOrStore(jarPath+"#friends", true); !warned {
			fmt.Fprintf(os.Stderr, "warning: %s predates friend path support; analyzing without the %d associate jar(s), so uses of their internal declarations compile with errors and skip incremental snapshots (rebuild or update the jar)\n", jarPath, len(friends))
		}
		return out
	}
	for _, jar := range friends {
		out = append(out, "--friend-path", AbsolutePath(jar))
	}
	return out
}
