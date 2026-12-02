package main

import (
	"strings"
	"testing"
)

// A warm CLI run after an edit to a properties file a module-scope Gradle rule
// reads reports what a cold run reports. The findings bundle keyed the build
// scripts, gradle.properties files and version catalogs, but not
// gradle/gradle.properties, local.properties or the wrapper properties (#2144).
func TestWarmRunFollowsPropertiesFilesTheGradleRulesRead(t *testing.T) {
	cases := []struct {
		name, rule, file, finding, clean string
	}{
		{"gradle/gradle.properties", "DependencyVerificationDisabled", "gradle/gradle.properties",
			"org.gradle.dependency.verification=off\n", "org.gradle.dependency.verification=strict\n"},
		{"local.properties", "ProxyPassword", "local.properties",
			"systemProp.http.proxyPassword=hunter2\n", "systemProp.http.proxyHost=proxy\n"},
		{"gradle-wrapper.properties", "UsingHttp", "gradle/wrapper/gradle-wrapper.properties",
			"distributionUrl=http\\://services.gradle.org/distributions/gradle-8.0-bin.zip\n",
			"distributionUrl=https\\://services.gradle.org/distributions/gradle-8.0-bin.zip\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := shortTempDir(t)
			writeRepoFile(t, repo, "settings.gradle.kts", "rootProject.name = \"demo\"\ninclude(\":app\")\n")
			writeRepoFile(t, repo, "app/build.gradle.kts", "plugins { kotlin(\"jvm\") }\n")
			writeRepoFile(t, repo, "app/src/main/kotlin/Main.kt", "package app\n\nfun main() {}\n")
			writeRepoFile(t, repo, tc.file, tc.finding)
			args := []string{"--enable-rules", tc.rule, repo}

			cold := parityFindings(t, repo, false, args...)
			if !strings.Contains(cold, tc.rule) {
				t.Fatalf("cold run lacks the %s finding: %s", tc.rule, cold)
			}
			if first := cliFindings(t, repo, args...); first != cold { // writes the caches
				t.Fatalf("first CLI run differs from cold:\ncli:  %s\ncold: %s", first, cold)
			}
			writeRepoFile(t, repo, tc.file, tc.clean)
			want := parityFindings(t, repo, false, args...)
			if strings.Contains(want, tc.rule) {
				t.Fatalf("cold run after the edit still reports %s: %s", tc.rule, want)
			}
			if got := cliFindings(t, repo, args...); got != want {
				t.Fatalf("warm CLI run after the %s edit differs from cold:\nwarm: %s\ncold: %s", tc.file, got, want)
			}
		})
	}
}
