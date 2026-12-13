package scan

import "flag"

// sdkFlags are the scan flags that supply Android SDK levels for files whose
// own build file or manifest declares none. A new SDK default flag adds its
// field and registration here (#2198).
type sdkFlags struct {
	MinSdk    *int
	TargetSdk *int
}

func (g *sdkFlags) register(fs *flag.FlagSet) {
	g.MinSdk = fs.Int("min-sdk", 0, "Android minSdk of files whose own build.gradle(.kts) or AndroidManifest.xml (in their directory or above) declares none, e.g. a Bazel android_binary's manifest_values; 0 = unknown. Runs in-process")
	g.TargetSdk = fs.Int("target-sdk", 0, "Android targetSdk of files whose own build file or manifest declares none, as --min-sdk; 0 = unknown. Runs in-process")
}
