package rules

import (
	"fmt"
	"testing"

	"github.com/kaeawc/krit/internal/librarymodel"
)

// `x ?: run { … }` proves x non-null only when the run block's last statement exits the function; the statements
// before it (logging, cleanup) do not matter.
func TestNullSafeMutableLiveDataElvisRunExit(t *testing.T) {
	src := `package test

import android.util.Log
import androidx.lifecycle.MutableLiveData

class Model {
    val live = MutableLiveData<String>()

    fun logThenReturn(x: String?) { x ?: run { Log.w("t", "m"); return }; live.value = x }

    fun multiLine(x: String?) {
        x ?: run {
            Log.w("t", "m")
            return
        }
        live.value = x
    }

    fun declared(x: String?) {
        val y = x ?: run {
            println("missing")
            throw IllegalStateException()
        }
        live.value = x
        println(y)
    }

    fun returnOnly(x: String?) {
        x ?: run { return }
        live.value = x
    }

    fun returnLater(): Unit = Unit

    fun callsReturnLater(x: String?) {
        x ?: run { returnLater() }
        live.value = x
    }

    fun returnsFromRun(x: String?) {
        x ?: run { println(); return@run }
        live.value = x
    }

    fun exitsFirst(x: String?) {
        x ?: run {
            if (x == null) println()
        }
        live.value = x
    }
}
`
	got := runAxlRule(t, "NullSafeMutableLiveData", "Model.kt", src, librarymodel.ProjectProfile{})
	var lines []int
	for _, f := range got {
		lines = append(lines, f.Line)
	}
	want := []int{37, 42, 49}
	if len(lines) != len(want) {
		t.Fatalf("want findings on lines %v, got %v", want, lines)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("want findings on lines %v, got %v", want, lines)
		}
	}
}

// A backtick-escaped reference names the same declaration as a bare one (#2114 review): `x` in the loop body is the
// nullable loop variable, so the assignment is reported, and a bare x is too.
func TestNullSafeMutableLiveDataBacktickNames(t *testing.T) {
	src := `package test

import androidx.lifecycle.MutableLiveData

class Model {
    val live = MutableLiveData<String>()

    fun escaped(xs: List<String?>) {
        for (` + "`x`" + `: String? in xs) live.value = ` + "`x`" + `
    }

    fun bare(xs: List<String?>) {
        for (x: String? in xs) live.value = x
    }
}
`
	got := runAxlRule(t, "NullSafeMutableLiveData", "Model.kt", src, librarymodel.ProjectProfile{})
	var lines []int
	for _, f := range got {
		lines = append(lines, f.Line)
	}
	if len(lines) != 2 || lines[0] != 9 || lines[1] != 13 {
		t.Fatalf("want findings on lines [9 13], got %v", lines)
	}
}

// After `x = rhs` Kotlin types x as rhs's type, so assigning a value that is not provably nullable keeps the smart
// cast a null check gave, while the null literal or a nullable value ends it (#2125).
func TestNullSafeMutableLiveDataAssignmentKeepsSmartCastForNonNull(t *testing.T) {
	src := `package test

import androidx.lifecycle.MutableLiveData

fun nonNullCall(): String = "a"
fun nullableCall(): String? = null

class Model {
    val live = MutableLiveData<String>()

    fun assignsConstant(y: String?) {
        var x: String? = y
        if (x != null) { x = "a"; live.value = x }
    }

    fun assignsAfterElvis(y: String?) {
        var x: String? = y
        x ?: return
        x = nonNullCall()
        live.value = x
    }

    fun assignsNullable(y: String?) {
        var x: String? = y
        if (x != null) { x = y; live.value = x }
    }

    fun assignsNullLiteral(y: String?) {
        var x: String? = y
        if (x != null) { x = null; live.value = x }
    }

    fun assignsNullableCall(y: String?) {
        var x: String? = y
        x ?: return
        x = nullableCall()
        live.value = x
    }

    fun assignsItself(y: String?) {
        var x: String? = y
        if (x != null) { x = x; live.value = x }
    }

    fun assignsTemplate(y: String?) {
        var x: String? = y
        if (x != null) { x = "v=$y"; live.value = x }
    }

    fun assignsBangBang(y: String?) {
        var x: String? = y
        if (x != null) { x = y!!; live.value = x }
    }

    fun assignsMapLookup(y: String?, m: Map<String, String>) {
        var x: String? = y
        if (x != null) { x = m["k"]; live.value = x }
    }

    fun assignsElvis(y: String?, z: String?) {
        var x: String? = y
        if (x != null) { x = y ?: z; live.value = x }
    }

    fun assignsSafeCall(y: String?) {
        var x: String? = y
        if (x != null) { x = y?.trim(); live.value = x }
    }

    fun assignsParenthesizedNull(y: String?) {
        var x: String? = y
        if (x != null) { x = (null); live.value = x }
    }

    fun assignsCycle(y: String?) {
        var x: String? = y
        var z: String? = y
        if (x != null) { x = z; z = x; live.value = x }
    }
}
`
	got := runAxlRule(t, "NullSafeMutableLiveData", "Model.kt", src, librarymodel.ProjectProfile{})
	var lines []int
	for _, f := range got {
		lines = append(lines, f.Line)
	}
	// Only the assignments of a nullable value, of null or of a shape that cannot be typed report; a constant, a
	// template, `!!` and x = x keep the proof that held before them.
	want := []int{25, 30, 37, 57, 62, 67, 72, 78}
	if fmt.Sprint(lines) != fmt.Sprint(want) {
		t.Fatalf("want findings on lines %v, got %v", want, lines)
	}
}

// A receiverless call, or one on `this`, reaches the suspend members a class inherits from a same-file supertype,
// not only those of the enclosing class (#2125).
func TestUnsafeLifecycleWhenUsageInheritedSameFileSuspendMembers(t *testing.T) {
	src := `package test

import android.widget.TextView
import androidx.fragment.app.Fragment
import androidx.lifecycle.whenStarted

open class BaseFragment : Fragment() {
    suspend fun load() {}
}

interface Loader {
    suspend fun fetch() {}
}

class Screen : BaseFragment(), Loader {
    lateinit var label: TextView

    suspend fun inherited() {
        lifecycle.whenStarted {
            try {
                load()
            } finally {
                label.text = "x"
            }
        }
    }

    suspend fun thisQualified() {
        lifecycle.whenStarted {
            try {
                this.load()
            } finally {
                label.text = "x"
            }
        }
    }

    suspend fun fromInterface() {
        lifecycle.whenStarted {
            try {
                fetch()
            } finally {
                label.text = "x"
            }
        }
    }
}

open class Unrelated {
    suspend fun load() {}
}

open class Root {
    suspend fun deep() {}

    private suspend fun hidden() {}
}

open class Mid : Root()

class Leaf : Mid() {
    lateinit var label: TextView

    suspend fun transitive() {
        lifecycle.whenStarted {
            try {
                deep()
            } finally {
                label.text = "x"
            }
        }
    }

    suspend fun privateSuper() {
        lifecycle.whenStarted {
            try {
                hidden()
            } finally {
                label.text = "x"
            }
        }
    }
}

class Plain : Fragment() {
    lateinit var label: TextView

    fun load() {}

    suspend fun notInherited() {
        lifecycle.whenStarted {
            try {
                load()
            } finally {
                label.text = "x"
            }
        }
    }
}
`
	got := runAxlRule(t, "UnsafeLifecycleWhenUsage", "Screen.kt", src, librarymodel.ProjectProfile{})
	var lines []int
	for _, f := range got {
		lines = append(lines, f.Line)
	}
	if want := []int{23, 33, 43, 69}; fmt.Sprint(lines) != fmt.Sprint(want) {
		t.Fatalf("want findings on lines %v, got %v", want, lines)
	}
}
