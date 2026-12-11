package scan

import (
	"flag"
	"path/filepath"
	"reflect"
	"testing"
)

// TestFlagGroupFieldsRegistered fails when a field added to a feature flag
// group (#2198) is not registered by its group's register method.
func TestFlagGroupFieldsRegistered(t *testing.T) {
	f := registerScanFlags(flag.NewFlagSet("test", flag.ContinueOnError))
	for _, group := range []any{f.cacheFlags, f.profileFlags} {
		v := reflect.ValueOf(group)
		for i := range v.NumField() {
			if v.Field(i).IsNil() {
				t.Errorf("%s.%s is not registered", v.Type().Name(), v.Type().Field(i).Name)
			}
		}
	}
}

// TestFlagGroupsReachDaemonArgs checks that a delegated scan's request
// carries every field of the cache and profile option groups, so a field
// added to daemon.CacheOptions or daemon.ProfileOptions that daemonOptions
// forgets to copy fails here.
func TestFlagGroupsReachDaemonArgs(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	f := registerScanFlags(fs)
	if err := fs.Parse([]string{
		"--no-cache", "--no-parse-cache",
		"--perf-rules", "--profile-dispatch",
		"--cpuprofile", "cpu.prof", "--memprofile", "mem.prof",
	}); err != nil {
		t.Fatal(err)
	}
	args := buildDaemonAnalyzeArgs(f, []string{"/tmp"})
	for _, group := range []any{args.CacheOptions, args.ProfileOptions} {
		v := reflect.ValueOf(group)
		for i := range v.NumField() {
			if v.Field(i).IsZero() {
				t.Errorf("%s.%s is not sent to the daemon", v.Type().Name(), v.Type().Field(i).Name)
			}
		}
	}
	if !filepath.IsAbs(args.CPUProfilePath) || !filepath.IsAbs(args.MemProfilePath) {
		t.Errorf("profile paths = %q, %q; want absolute", args.CPUProfilePath, args.MemProfilePath)
	}
	if !args.ShowPerf {
		t.Error("--perf-rules must imply ShowPerf on the wire")
	}
}
