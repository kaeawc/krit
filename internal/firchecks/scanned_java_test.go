package firchecks

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/oracle"
)

// A scanned Java file that no source directory holds is a root of the check's
// compile (#2353), so editing it must change the cached verdicts' key.
func TestCheckFingerprintFollowsScannedJavaFileRoot(t *testing.T) {
	root := t.TempDir()
	kt := filepath.Join(root, "app", "src", "main", "kotlin", "p", "VisitLabel.kt")
	java := filepath.Join(root, "app", "src", "main", "java", "p", "VisitCounter.java")
	for path, content := range map[string]string{
		kt:   "package p\nfun label() = VisitCounter.count()\n",
		java: "package p; public class VisitCounter { public static int count() { return 1; } }\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sourceDirs := oracle.FindSourceDirs([]string{kt, java})
	if len(sourceDirs) != 1 || sourceDirs[0] != java {
		t.Fatalf("FindSourceDirs = %v, want [%s]", sourceDirs, java)
	}
	before := CheckCacheFingerprint("", sourceDirs, []string{kt}, nil, "", nil, nil, FileFacts{})
	if err := os.WriteFile(java, []byte("package p; public class VisitCounter { public static String count() { return \"\"; } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	after := CheckCacheFingerprint("", sourceDirs, []string{kt}, nil, "", nil, nil, FileFacts{})
	if before == after {
		t.Fatal("CheckCacheFingerprint unchanged after editing the scanned Java file")
	}
}
