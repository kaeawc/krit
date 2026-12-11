package rules_test

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// runSecretInSourceAcrossFiles writes sources (file name -> content) to one directory, indexes them all with one
// resolver and returns SecretInSource's findings positions in target.
func runSecretInSourceAcrossFiles(t *testing.T, sources map[string]string, target string) string {
	t.Helper()
	dir := t.TempDir()
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	var files []*scanner.File
	var targetFile *scanner.File
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(sources[name]), 0o600); err != nil {
			t.Fatal(err)
		}
		parse := scanner.ParseFile
		if filepath.Ext(name) == ".java" {
			parse = scanner.ParseJavaFile
		}
		file, err := parse(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
		if name == target {
			targetFile = file
		}
	}
	resolver := typeinfer.NewResolver()
	resolver.IndexFilesParallel(files, 1)
	for _, r := range api.Registry {
		if r.ID == "SecretInSource" {
			cols := rules.NewDispatcher([]*api.Rule{r}, resolver).Run(targetFile)
			return findingPositions(cols.Findings())
		}
	}
	t.Fatal("SecretInSource not registered")
	return ""
}

const secretKeysJava = `package test.keys;

import android.annotation.SuppressLint;

public class JKeys {
    public static final String JKEY = "AIzaSyA1234567890123456789012345678901";
    public static String MUTABLE = "AIzaSyB1234567890123456789012345678901";
    public static final String SHORT = "AIzaShort";
    public static final String OTHER = "BIzaSyC1234567890123456789012345678901";
    @SuppressLint("SecretInSource")
    public static final String SUPPRESSED = "AIzaSyD1234567890123456789012345678901";
}

@SuppressWarnings("SecretInSource")
class JQuiet {
    static final String KEY = "AIzaSyF1234567890123456789012345678901";
}

interface JIface {
    String KEY = "AIzaSyG1234567890123456789012345678901";
}
`

const secretKeysKotlin = `package test.keys

object KKeys {
    const val KEY = "AIzaSyH1234567890123456789012345678901"
    val PLAIN = "AIzaSyI1234567890123456789012345678901"
    var MUTABLE = "AIzaSyJ1234567890123456789012345678901"
    val TEMPLATE = "AIzaSyK123456789012345678901234567890${1}"
    val GETTER get() = "AIzaSyL1234567890123456789012345678901"
    @Suppress("SecretInSource")
    const val SUPPRESSED = "AIzaSyM1234567890123456789012345678901"
}

class KHolder {
    companion object {
        const val KEY = "AIzaSyN1234567890123456789012345678901"
    }
}
`

// #1618: a key in a constant declared in another file is reported, as Lint does when the declaring file is in the
// project's source folders. Mutable, computed, suppressed and non-key constants are not.
func TestSecretInSourceAcrossFilesJava(t *testing.T) {
	use := `package test.pkg;

import com.google.ai.client.generativeai.GenerativeModel;
import test.keys.JKeys;
import test.keys.KKeys;
import test.keys.KHolder;
import static test.keys.JKeys.JKEY;

class Use {
    void f() {
        new GenerativeModel("gemini", JKeys.JKEY, "");
        new GenerativeModel("gemini", JKEY, "");
        new GenerativeModel("gemini", test.keys.JKeys.JKEY, "");
        new GenerativeModel("gemini", KKeys.KEY, "");
        new GenerativeModel("gemini", KHolder.KEY, "");
        new GenerativeModel("gemini", JKeys.MUTABLE, "");
        new GenerativeModel("gemini", JKeys.SHORT, "");
        new GenerativeModel("gemini", JKeys.OTHER, "");
        new GenerativeModel("gemini", JKeys.SUPPRESSED, "");
        new GenerativeModel("gemini", JKeys.MISSING, "");
        new GenerativeModel("gemini", Unknown.KEY, "");
    }
}
`
	sources := map[string]string{"keys/JKeys.java": secretKeysJava, "keys/KKeys.kt": secretKeysKotlin, "pkg/Use.java": use}
	if got, want := runSecretInSourceAcrossFiles(t, sources, "pkg/Use.java"), "11:39,12:39,13:39,14:39,15:39"; got != want {
		t.Errorf("SecretInSource positions = %s, want %s", got, want)
	}
}

func TestSecretInSourceAcrossFilesKotlin(t *testing.T) {
	use := `package test.keys

import com.google.ai.client.generativeai.GenerativeModel
import test.keys.KKeys.KEY

fun f() {
    GenerativeModel("gemini", KKeys.KEY)
    GenerativeModel("gemini", KEY)
    GenerativeModel("gemini", KKeys.PLAIN)
    GenerativeModel("gemini", KHolder.KEY)
    GenerativeModel("gemini", JKeys.JKEY)
    GenerativeModel("gemini", JIface.KEY)
    GenerativeModel("gemini", KKeys.MUTABLE)
    GenerativeModel("gemini", KKeys.TEMPLATE)
    GenerativeModel("gemini", KKeys.GETTER)
    GenerativeModel("gemini", KKeys.SUPPRESSED)
    GenerativeModel("gemini", JQuiet.KEY)
    GenerativeModel("gemini", QKeys.KEY)
}
`
	quiet := `@file:Suppress("SecretInSource")

package test.keys

object QKeys { const val KEY = "AIzaSyO1234567890123456789012345678901" }
`
	sources := map[string]string{"keys/JKeys.java": secretKeysJava, "keys/KKeys.kt": secretKeysKotlin, "keys/QKeys.kt": quiet, "Use.kt": use}
	if got, want := runSecretInSourceAcrossFiles(t, sources, "Use.kt"), "7:31,8:31,9:31,10:31,11:31,12:31"; got != want {
		t.Errorf("SecretInSource positions = %s, want %s", got, want)
	}
}

// Local lookalikes shadow the other file's constant: a same-file class, a local variable or a parameter named like
// the owner.
func TestSecretInSourceAcrossFilesShadowing(t *testing.T) {
	use := `package test.keys

import com.google.ai.client.generativeai.GenerativeModel

class Lookalike {
    object KKeys { val KEY = "short" }
    fun f(JKeys: Any) {
        GenerativeModel("gemini", KKeys.KEY)
        val KHolder = Any()
        GenerativeModel("gemini", KHolder.KEY)
    }
}
`
	sources := map[string]string{"keys/JKeys.java": secretKeysJava, "keys/KKeys.kt": secretKeysKotlin, "Use.kt": use}
	if got := runSecretInSourceAcrossFiles(t, sources, "Use.kt"); got != "" {
		t.Errorf("SecretInSource reported a shadowed constant: %s", got)
	}
}
