package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestAndroidxLifecycleWarmRunAfterOtherFileEdit runs a cold scan, changes a supertype in *another* file, and checks
// that the warm (cached) scan reports exactly what an uncached scan does for the lifecycle rules whose verdicts
// depend on class ancestry (#1759 review; #1778). The rules prove ancestry across files through the resolver
// (#1781); the per-file cache re-analyzes a file when a declaration it resolves through changes.
func TestAndroidxLifecycleWarmRunAfterOtherFileEdit(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/main/kotlin/p/Models.kt", `package p

import androidx.lifecycle.ViewModel

open class BaseViewModel : ViewModel()
class ChildViewModel : BaseViewModel()
`)
	write("src/main/kotlin/p/Screen.kt", `package p

import androidx.compose.runtime.Composable
import androidx.lifecycle.ViewModel

class LocalViewModel : ViewModel()

@Composable
fun Screen() {
    val vm = ChildViewModel()
    val local = LocalViewModel()
}
`)
	write("src/main/kotlin/p/Base.kt", `package p

import androidx.fragment.app.Fragment

open class BaseFragment : Fragment()
`)
	write("src/main/kotlin/p/Frag.kt", `package p

import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.launch

class MyFragment : BaseFragment() {
    override fun onStart() {
        super.onStart()
        lifecycleScope.launch { repeatOnLifecycle(Lifecycle.State.STARTED) {} }
    }
}
`)
	rules := map[string]bool{"ViewModelConstructorInComposable": true, "RepeatOnLifecycleWrongUsage": true}
	scan := func(extra ...string) []string {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-type-oracle", "-f", "json", "-q"}, extra...)
		stdout, stderr, code := runKrit(t, append(args, dir)...)
		if code > 1 {
			t.Fatalf("krit exited %d: %s", code, stderr)
		}
		var report struct {
			Findings []scopeFinding `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		var keys []string
		for _, f := range report.Findings {
			if rules[f.Rule] {
				keys = append(keys, fmt.Sprintf("%s %s:%d", f.Rule, filepath.Base(f.File), f.Line))
			}
		}
		sort.Strings(keys)
		return keys
	}
	const ancestry = "RepeatOnLifecycleWrongUsage Frag.kt:11\nViewModelConstructorInComposable Screen.kt:10\n" +
		"ViewModelConstructorInComposable Screen.kt:11"
	const localOnly = "ViewModelConstructorInComposable Screen.kt:11"
	if cold := strings.Join(scan(), "\n"); cold != ancestry {
		t.Fatalf("cold scan: want the cross-file ChildViewModel and BaseFragment subclass too, got:\n%s", cold)
	}
	viewModels := "package p\n\nimport androidx.lifecycle.ViewModel\n\nopen class BaseViewModel : ViewModel()\nclass ChildViewModel : BaseViewModel()\n"
	fragments := "package p\n\nimport androidx.fragment.app.Fragment\n\nopen class BaseFragment : Fragment()\n"
	childOnly := "package p\n\nclass ChildViewModel : BaseViewModel()\n"
	baseViewModel := "package p\n\nimport androidx.lifecycle.ViewModel\n\nopen class BaseViewModel : ViewModel()\n"
	for _, step := range []struct {
		name, models, base, baseModels, want string
	}{
		// The other files' classes stop being a ViewModel and a Fragment; Screen.kt and Frag.kt are unchanged.
		{"supertypes dropped", "package p\n\nopen class BaseViewModel\nclass ChildViewModel : BaseViewModel()\n", "package p\n\nopen class BaseFragment\n", "package p\n", localOnly},
		{"supertypes restored", viewModels, fragments, "package p\n", ancestry},
		// An imported lookalike in the other file is not androidx's ViewModel or Fragment.
		{"lookalike supertypes", strings.Replace(viewModels, "androidx.lifecycle.ViewModel", "com.mycorp.mvvm.ViewModel", 1),
			strings.Replace(fragments, "androidx.fragment.app.Fragment", "com.mycorp.ui.Fragment", 1), "package p\n", localOnly},
		// Transitively: BaseViewModel moves to a third file, which alone then stops extending ViewModel.
		{"base in a third file", childOnly, fragments, baseViewModel, ancestry},
		{"third file drops ViewModel", childOnly, fragments, "package p\n\nopen class BaseViewModel\n",
			"RepeatOnLifecycleWrongUsage Frag.kt:11\n" + localOnly},
	} {
		write("src/main/kotlin/p/Models.kt", step.models)
		write("src/main/kotlin/p/Base.kt", step.base)
		write("src/main/kotlin/p/BaseModels.kt", step.baseModels)
		warm := strings.Join(scan(), "\n")
		uncached := strings.Join(scan("--no-cache"), "\n")
		if uncached != step.want {
			t.Fatalf("%s: --no-cache findings:\n%s\nwant:\n%s", step.name, uncached, step.want)
		}
		if warm != uncached {
			t.Fatalf("%s: warm scan after another file changed differs from --no-cache:\nwarm:     %s\nno-cache: %s", step.name, warm, uncached)
		}
	}
}
