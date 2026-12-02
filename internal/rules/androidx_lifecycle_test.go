package rules

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/librarymodel"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// runAxlRuleWithResolver runs one registered rule on the first of several Kotlin sources, with a type resolver
// indexed over all of them.
func runAxlRuleWithResolver(t *testing.T, ruleID string, sources map[string]string, target string) []scanner.Finding {
	t.Helper()
	dir := t.TempDir()
	var files []*scanner.File
	var targetFile *scanner.File
	for name, src := range sources {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		file, err := scanner.ParseFile(context.Background(), path)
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
		if r.ID == ruleID {
			cols := NewDispatcher([]*api.Rule{r}, resolver).Run(targetFile)
			return cols.Findings()
		}
	}
	t.Fatalf("rule %s not registered", ruleID)
	return nil
}

// ViewModel ancestry is proven across files through the resolver (#1781): a ViewModel declared in another file,
// through a project base class there, is reported, as is a same-file one. A class extending an imported lookalike
// ViewModel in another file, or one the resolver cannot place, is not.
func TestViewModelConstructorInComposableAcrossFiles(t *testing.T) {
	models := `package com.example

import androidx.lifecycle.ViewModel

open class BaseViewModel : ViewModel()
class ChildViewModel : BaseViewModel()
`
	lookalikes := `package com.example

import com.mycorp.mvvm.ViewModel

class LookalikeViewModel : ViewModel()
`
	screen := `package com.example

import androidx.compose.runtime.Composable
import androidx.lifecycle.ViewModel

class LocalViewModel : ViewModel()

@Composable
fun Screen() {
    val vm = ChildViewModel()
    val local = LocalViewModel()
    val lookalike = LookalikeViewModel()
    val unknown = UnknownViewModel()
}
`
	got := runAxlRuleWithResolver(t, "ViewModelConstructorInComposable",
		map[string]string{"Models.kt": models, "Lookalikes.kt": lookalikes, "Screen.kt": screen}, "Screen.kt")
	var lines []int
	for _, f := range got {
		lines = append(lines, f.Line)
	}
	if len(lines) != 2 || lines[0] != 10 || lines[1] != 11 {
		t.Fatalf("want the cross-file ChildViewModel (line 10) and the same-file LocalViewModel (line 11), got lines %v", lines)
	}
	// Without a resolver only the same-file proof is available.
	if got := runAxlRuleWithResolver(t, "ViewModelConstructorInComposable", map[string]string{"Screen.kt": screen}, "Screen.kt"); len(got) != 1 || got[0].Line != 11 {
		t.Fatalf("with Screen.kt alone, want only line 11, got %v", got)
	}
}

// RepeatOnLifecycleWrongUsage proves Fragment ancestry across files too (#1781); a lookalike Fragment base does not
// count.
func TestRepeatOnLifecycleWrongUsageAcrossFiles(t *testing.T) {
	base := `package com.example

import androidx.fragment.app.Fragment

open class BaseFragment : Fragment()
`
	lookalike := `package com.example

import com.mycorp.ui.Fragment

open class LookalikeFragment : Fragment()
`
	frags := `package com.example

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

class OtherFragment : LookalikeFragment() {
    override fun onStart() {
        super.onStart()
        lifecycleScope.launch { repeatOnLifecycle(Lifecycle.State.STARTED) {} }
    }
}
`
	got := runAxlRuleWithResolver(t, "RepeatOnLifecycleWrongUsage",
		map[string]string{"Base.kt": base, "Lookalike.kt": lookalike, "Frags.kt": frags}, "Frags.kt")
	if len(got) != 1 || got[0].Line != 11 {
		t.Fatalf("want only MyFragment's repeatOnLifecycle (line 11), got %v", got)
	}
}

// #1759 review (P2): a `.lifecycle` property of a same-file class that is not a Lifecycle is not reported.
func TestLifecycleCurrentStateNeedsLifecycleReceiver(t *testing.T) {
	src := `package com.example

import androidx.compose.material.Text
import androidx.compose.runtime.Composable
import androidx.lifecycle.LifecycleOwner

class FakeLifecycle { val currentState = 0 }
class Screen { val lifecycle = FakeLifecycle() }

@Composable
fun Status(screen: Screen, owner: LifecycleOwner, other: Unknown) {
    Text("${screen.lifecycle.currentState}")
    Text("${owner.lifecycle.currentState}")
    Text("${other.lifecycle.currentState}")
}
`
	got := runAxlRule(t, "LifecycleCurrentStateInComposition", "S.kt", src, librarymodel.ProjectProfile{})
	var lines []int
	for _, f := range got {
		lines = append(lines, f.Line)
	}
	// Line 13 is a LifecycleOwner; line 14's owner type is not in the file, so the property name decides.
	if len(lines) != 2 || lines[0] != 13 || lines[1] != 14 {
		t.Fatalf("want findings on lines 13 and 14, got %v", lines)
	}
}

// #1759 review (P3): as in the detector, an assignment to a local, or of a local, does not reset the verdict.
func TestTestLifecycleOwnerInCoroutineLocalAssignments(t *testing.T) {
	src := `package com.example

import androidx.lifecycle.Lifecycle
import androidx.lifecycle.testing.TestLifecycleOwner
import kotlinx.coroutines.test.runTest

fun t() = runTest {
    val owner = TestLifecycleOwner()
    owner.currentState = Lifecycle.State.RESUMED
    var x = 0
    val y = 1
    x = y
}
`
	if got := runAxlRule(t, "TestLifecycleOwnerInCoroutine", "T.kt", src, librarymodel.ProjectProfile{}); len(got) != 1 {
		t.Fatalf("want 1 finding, got %v", got)
	}
}

// super.onStart() reaches the library method, so it is not followed into the class's own onStart again.
func TestRepeatOnLifecycleSuperCallNotFollowed(t *testing.T) {
	src := `package com.example

import androidx.fragment.app.Fragment
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.launch

class F : Fragment() {
    override fun onStart() {
        super.onStart()
        lifecycleScope.launch { repeatOnLifecycle(Lifecycle.State.STARTED) {} }
        this.helper()
    }

    fun helper() {
        lifecycleScope.launch { repeatOnLifecycle(Lifecycle.State.STARTED) {} }
    }
}
`
	got := runAxlRuleWithResolver(t, "RepeatOnLifecycleWrongUsage", map[string]string{"F.kt": src}, "F.kt")
	if len(got) != 2 {
		t.Fatalf("want 2 findings (onStart and this.helper()), got %v", got)
	}
}

// #1759 second-pass review (P2): a simple name imported from another package is a lookalike, not the androidx
// class.
func TestLifecycleAncestryRejectsImportedLookalikes(t *testing.T) {
	vm := `package com.example

import androidx.compose.runtime.Composable
import com.mycorp.mvvm.ViewModel

class Presenter : ViewModel()

@Composable
fun Screen() {
    val p = Presenter()
}
`
	if got := runAxlRule(t, "ViewModelConstructorInComposable", "Vm.kt", vm, librarymodel.ProjectProfile{}); len(got) != 0 {
		t.Errorf("imported com.mycorp ViewModel: want no findings, got %v", got)
	}
	frag := `package com.example

import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import com.mycorp.ui.Fragment
import kotlinx.coroutines.launch

class Screen : Fragment() {
    override fun onStart() {
        lifecycleScope.launch { repeatOnLifecycle(Lifecycle.State.STARTED) {} }
    }
}
`
	if got := runAxlRule(t, "RepeatOnLifecycleWrongUsage", "Frag.kt", frag, librarymodel.ProjectProfile{}); len(got) != 0 {
		t.Errorf("imported com.mycorp Fragment: want no findings, got %v", got)
	}
	star := `package com.example

import androidx.fragment.app.*
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.launch

class Screen : Fragment() {
    override fun onStart() {
        lifecycleScope.launch { repeatOnLifecycle(Lifecycle.State.STARTED) {} }
    }
}
`
	if got := runAxlRule(t, "RepeatOnLifecycleWrongUsage", "Star.kt", star, librarymodel.ProjectProfile{}); len(got) != 1 {
		t.Errorf("star-imported androidx Fragment: want 1 finding, got %v", got)
	}
}

// An owner built with an unconfined dispatcher runs the setter's runBlocking inline, so it cannot hang (#2135).
func TestTestLifecycleOwnerInCoroutineUnconfinedOwner(t *testing.T) {
	header := `package com.example

import androidx.lifecycle.Lifecycle
import androidx.lifecycle.testing.TestLifecycleOwner
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest

`
	cases := []struct {
		name, body string
		want       int
	}{
		{"top-level unconfined test dispatcher", `
private val pageOwner = TestLifecycleOwner(Lifecycle.State.RESUMED, coroutineDispatcher = UnconfinedTestDispatcher())
fun t() = runTest { pageOwner.currentState = Lifecycle.State.CREATED }`, 0},
		{"local unconfined test dispatcher", `
fun t() = runTest {
    val owner = TestLifecycleOwner(coroutineDispatcher = UnconfinedTestDispatcher())
    owner.currentState = Lifecycle.State.STARTED
}`, 0},
		{"Dispatchers.Unconfined", `
fun t() = runTest {
    val owner = TestLifecycleOwner(coroutineDispatcher = Dispatchers.Unconfined)
    owner.currentState = Lifecycle.State.STARTED
}`, 0},
		{"positional dispatcher", `
fun t() = runTest {
    val owner = TestLifecycleOwner(Lifecycle.State.CREATED, UnconfinedTestDispatcher())
    owner.currentState = Lifecycle.State.STARTED
}`, 0},
		{"class member owner, implicit receiver", `
class Holder {
    private val owner = TestLifecycleOwner(coroutineDispatcher = UnconfinedTestDispatcher())
    fun t() = runTest { owner.currentState = Lifecycle.State.STARTED }
}`, 0},
		{"positional Dispatchers.Unconfined", `
fun t() = runTest {
    val owner = TestLifecycleOwner(Lifecycle.State.CREATED, Dispatchers.Unconfined)
    owner.currentState = Lifecycle.State.STARTED
}`, 0},
		{"owner declared in another function", `
val shared = TestLifecycleOwner()
fun t() = runTest {
    val local = TestLifecycleOwner(coroutineDispatcher = UnconfinedTestDispatcher())
    shared.currentState = Lifecycle.State.STARTED
}`, 1},
		{"standard test dispatcher still reports", `
fun t() = runTest {
    val owner = TestLifecycleOwner(coroutineDispatcher = StandardTestDispatcher())
    owner.currentState = Lifecycle.State.STARTED
}`, 1},
		{"no dispatcher still reports", `
fun t() = runTest {
    val owner = TestLifecycleOwner()
    owner.currentState = Lifecycle.State.STARTED
}`, 1},
		{"other receiver still reports", `
fun t(owner: TestLifecycleOwner) = runTest {
    owner.currentState = Lifecycle.State.STARTED
}`, 1},
		{"another owner is not exempted", `
fun t() = runTest {
    val safe = TestLifecycleOwner(coroutineDispatcher = UnconfinedTestDispatcher())
    val owner = TestLifecycleOwner()
    owner.currentState = Lifecycle.State.STARTED
}`, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runAxlRule(t, "TestLifecycleOwnerInCoroutine", "T.kt", header+tc.body, librarymodel.ProjectProfile{})
			if len(got) != tc.want {
				t.Fatalf("want %d findings, got %v", tc.want, got)
			}
		})
	}
}

// A Dispatchers that is not kotlinx.coroutines.Dispatchers does not make an owner safe.
func TestTestLifecycleOwnerInCoroutineLookalikeDispatchers(t *testing.T) {
	src := `package com.example

import androidx.lifecycle.Lifecycle
import androidx.lifecycle.testing.TestLifecycleOwner
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.test.runTest

object Dispatchers {
    val Unconfined: CoroutineDispatcher? = null
}

fun t() = runTest {
    val owner = TestLifecycleOwner(coroutineDispatcher = Dispatchers.Unconfined)
    owner.currentState = Lifecycle.State.STARTED
}
`
	if got := runAxlRule(t, "TestLifecycleOwnerInCoroutine", "T.kt", src, librarymodel.ProjectProfile{}); len(got) != 1 {
		t.Fatalf("want 1 finding for a lookalike Dispatchers, got %v", got)
	}
}
