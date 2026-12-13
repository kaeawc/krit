// Package playsdkindexcmd implements `krit play-sdk-index`.
package playsdkindexcmd

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kaeawc/krit/internal/playsdkindex"
)

const usage = `usage: krit play-sdk-index <command> [flags]

Reads the Google Play SDK Index: the library versions Google Play flags as
outdated, vulnerable, non-compliant with Play policy, deprecated, or carrying a
critical issue. A scan never downloads it; only these commands do, and only
when not --offline.

Commands:
  fetch           download the snapshot now and replace the cached copy
  status          show the cached snapshot's age; no network call
  check [DIR]     report the dependencies under DIR (default .) that the index
                  flags, from version catalogs (*.versions.toml) and Gradle
                  build scripts, on their declaring lines. Downloads the
                  snapshot first when the cache is missing or older than --ttl.
                  Exits 1 when any dependency is flagged.

Flags:
  --offline        never use the network: read the cache only, and report
                   when it is stale (check, status)
  --snapshot FILE  read a vendored snapshot instead of the cache, with no
                   network call and no expiry (check, status)
  --cache-dir DIR  cache directory (default $KRIT_HOME/cache/play-sdk-index,
                   or ~/.krit/cache/play-sdk-index)
  --ttl DURATION   age after which the cache is refreshed (default 168h)
  --url URL        snapshot URL (default $KRIT_PLAY_SDK_INDEX_URL, or
                   ` + playsdkindex.DefaultURL + `)
  --json           print JSON (check, status)
`

// Run implements `krit play-sdk-index`.
func Run(args []string) int { return run(context.Background(), args, os.Stdout, os.Stderr) }

type flags struct {
	offline  bool
	snapshot string
	cacheDir string
	ttl      time.Duration
	url      string
	json     bool
}

func (f flags) options() playsdkindex.Options {
	return playsdkindex.Options{CacheDir: f.cacheDir, URL: f.url, TTL: f.ttl, Offline: f.offline, Snapshot: f.snapshot}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cmd := args[0]
	if cmd == "-h" || cmd == "--help" || cmd == "help" {
		fmt.Fprint(stdout, usage)
		return 0
	}
	fs := flag.NewFlagSet("play-sdk-index "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	var f flags
	fs.BoolVar(&f.offline, "offline", false, "never use the network")
	fs.StringVar(&f.snapshot, "snapshot", "", "vendored snapshot file")
	fs.StringVar(&f.cacheDir, "cache-dir", "", "cache directory")
	fs.DurationVar(&f.ttl, "ttl", playsdkindex.DefaultTTL, "cache expiry")
	fs.StringVar(&f.url, "url", "", "snapshot URL")
	fs.BoolVar(&f.json, "json", false, "print JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	switch cmd {
	case "fetch":
		if fs.NArg() > 0 || f.snapshot != "" {
			fmt.Fprint(stderr, usage)
			return 2
		}
		return runFetch(ctx, f, stdout, stderr)
	case "status":
		if fs.NArg() > 0 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		return runStatus(f, stdout, stderr)
	case "check":
		if fs.NArg() > 1 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		root := "."
		if fs.NArg() == 1 {
			root = fs.Arg(0)
		}
		return runCheck(ctx, f, root, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "krit play-sdk-index: unknown command %q\n", cmd)
		fmt.Fprint(stderr, usage)
		return 2
	}
}

func runFetch(ctx context.Context, f flags, stdout, stderr io.Writer) int {
	r, err := playsdkindex.Fetch(ctx, f.options())
	if err != nil {
		fmt.Fprintf(stderr, "krit: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "fetched %d libraries into %s (sha256 %s)\n", r.Index.Len(), r.Path, r.SHA256)
	return 0
}

type statusJSON struct {
	Source    playsdkindex.Source `json:"source"`
	Path      string              `json:"path"`
	SHA256    string              `json:"sha256"`
	Libraries int                 `json:"libraries"`
	FetchedAt *time.Time          `json:"fetchedAt,omitempty"`
	AgeSecs   int64               `json:"ageSeconds,omitempty"`
	Stale     bool                `json:"stale"`
}

func runStatus(f flags, stdout, stderr io.Writer) int {
	r, err := playsdkindex.Status(f.options())
	if err != nil {
		fmt.Fprintf(stderr, "krit: %v\n", err)
		if errors.Is(err, playsdkindex.ErrNoCache) {
			fmt.Fprintln(stderr, "krit: run `krit play-sdk-index fetch` to download it")
		}
		return 1
	}
	if f.json {
		out := statusJSON{Source: r.Source, Path: r.Path, SHA256: r.SHA256, Libraries: r.Index.Len(), Stale: r.Stale, AgeSecs: int64(r.Age / time.Second)}
		if !r.FetchedAt.IsZero() {
			out.FetchedAt = &r.FetchedAt
		}
		return writeJSON(stdout, stderr, out)
	}
	fmt.Fprintf(stdout, "source:    %s\npath:      %s\nsha256:    %s\nlibraries: %d\n", r.Source, r.Path, r.SHA256, r.Index.Len())
	if !r.FetchedAt.IsZero() {
		state := "fresh"
		if r.Stale {
			state = "stale"
		}
		fmt.Fprintf(stdout, "fetched:   %s (%s ago, %s; TTL %s)\n", r.FetchedAt.Format(time.RFC3339), r.Age.Round(time.Second), state, ttlOrDefault(f.ttl))
	}
	return 0
}

func ttlOrDefault(d time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return playsdkindex.DefaultTTL
}

type checkJSON struct {
	Snapshot statusJSON           `json:"snapshot"`
	Warning  string               `json:"warning,omitempty"`
	Matches  []playsdkindex.Match `json:"matches"`
}

func runCheck(ctx context.Context, f flags, root string, stdout, stderr io.Writer) int {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "krit: play-sdk-index check: %s is not a directory\n", root)
		return 2
	}
	r, err := playsdkindex.Load(ctx, f.options())
	if err != nil {
		fmt.Fprintf(stderr, "krit: %v\n", err)
		return 2
	}
	if r.Warning != "" {
		fmt.Fprintf(stderr, "krit: warning: %s\n", r.Warning)
	}
	matches, err := scan(r.Index, root, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "krit: %v\n", err)
		return 2
	}
	if f.json {
		out := checkJSON{
			Snapshot: statusJSON{Source: r.Source, Path: r.Path, SHA256: r.SHA256, Libraries: r.Index.Len(), Stale: r.Stale, AgeSecs: int64(r.Age / time.Second)},
			Warning:  r.Warning,
			Matches:  matches,
		}
		if !r.FetchedAt.IsZero() {
			out.Snapshot.FetchedAt = &r.FetchedAt
		}
		if out.Matches == nil {
			out.Matches = []playsdkindex.Match{}
		}
		if code := writeJSON(stdout, stderr, out); code != 0 {
			return code
		}
	} else {
		for _, m := range matches {
			fmt.Fprintf(stdout, "%s:%d: %s:%s:%s %s\n", m.Path, m.Line, m.Group, m.Artifact, m.Version, describe(m))
		}
	}
	if len(matches) > 0 {
		return 1
	}
	return 0
}

// describe summarizes the flags on a match in one line.
func describe(m playsdkindex.Match) string {
	var parts []string
	l := m.Labels
	if l.PolicyIssue {
		p := "violates Play policy"
		if len(l.PolicyViolations) > 0 {
			p += " (" + strings.Join(l.PolicyViolations, ", ") + ")"
		}
		parts = append(parts, p)
	}
	if l.SecurityIssue {
		v := "has security vulnerabilities"
		if len(l.Vulnerabilities) > 0 {
			v += " (" + strings.Join(l.Vulnerabilities, ", ") + ")"
		}
		parts = append(parts, v)
	}
	if l.Critical {
		c := "has a critical issue reported by its author"
		if l.CriticalDescription != "" {
			c += ": " + l.CriticalDescription
		}
		parts = append(parts, c)
	}
	if l.Outdated {
		parts = append(parts, "is marked outdated by its author")
	}
	if m.Deprecation != nil {
		parts = append(parts, "library is deprecated")
	}
	if l.Severity == playsdkindex.SeverityBlocking {
		parts = append(parts, "Play Console blocks releases with it")
	}
	return strings.Join(parts, "; ")
}

// skipDirs are directories a project scan never descends into.
var skipDirs = map[string]bool{
	".git": true, ".gradle": true, ".idea": true, ".krit": true, "build": true, "node_modules": true, "out": true,
}

// scan matches every version catalog and Gradle build script under root,
// reporting paths relative to root.
func scan(idx *playsdkindex.Index, root string, stderr io.Writer) ([]playsdkindex.Match, error) {
	var out []playsdkindex.Match
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && skipDirs[name] {
				return filepath.SkipDir
			}
			return nil
		}
		catalog := strings.HasSuffix(name, ".versions.toml")
		script := isBuildScript(name)
		if !catalog && !script {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		if catalog {
			ms, err := playsdkindex.MatchCatalog(idx, rel, data)
			if err != nil {
				fmt.Fprintf(stderr, "krit: warning: %s: %v\n", rel, err)
				return nil
			}
			out = append(out, ms...)
			return nil
		}
		out = append(out, playsdkindex.MatchBuildScript(idx, rel, string(data))...)
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Line < out[j].Line
	})
	return out, err
}

// isBuildScript reports whether name is a Gradle build script that can
// declare dependencies. Settings and init scripts cannot.
func isBuildScript(name string) bool {
	base := strings.TrimSuffix(strings.TrimSuffix(name, ".kts"), ".gradle")
	if base == name || !strings.HasSuffix(strings.TrimSuffix(name, ".kts"), ".gradle") {
		return false
	}
	return base != "settings" && base != "init"
}

func writeJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, "krit: %v\n", err)
		return 2
	}
	return 0
}
