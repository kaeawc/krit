package rules

import (
	"os"
	"path/filepath"
	"testing"
)

// An import inside a comment is not an import of the file (#2153).
func TestSlackJavaFileImportsIgnoreComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Widget.java")
	src := `package p;

// import fake.LineComment;
/* import fake.BlockComment;
   import fake.Another; */
import real.Widget;
import static real.Util.helper;
import real.other.Base; // import fake.Trailing;

public class Child extends Base {
    String s = "import fake.InString;";
}
`
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	got := slackJavaFileImports(path)
	for _, name := range []string{"LineComment", "BlockComment", "Another", "Trailing", "InString"} {
		if _, ok := got[name]; ok {
			t.Errorf("%s imported from a comment or string: %v", name, got)
		}
	}
	if got["Widget"] != "real.Widget" || got["Base"] != "real.other.Base" {
		t.Errorf("real imports lost: %v", got)
	}
}
