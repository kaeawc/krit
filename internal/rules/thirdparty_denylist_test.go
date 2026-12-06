package rules_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/scanner"
)

// The parity case (testdata/slack_lint/denylist) runs without a resolver; these cover what the source resolver
// adds and the lookalikes the case does not.

// A View subclass declared in source inherits View.setOnClickListener; a local class named View does not.
func TestDenyListedApiViewSubtypeThroughResolver(t *testing.T) {
	const src = `package com.example

import android.content.Context
import android.view.View

class MyButton(context: Context) : View(context)

fun f(button: MyButton) {
  button.setOnClickListener(null)
}
`
	if got := runRuleWithSourceResolver(t, "DenyListedApi", src); len(got) != 1 {
		t.Errorf("want one finding on a View subclass, got %v", got)
	}
	const lookalike = `package com.example

class View {
  fun setOnClickListener(listener: Any?) {}
}

fun f(view: View) {
  view.setOnClickListener(null)
}
`
	if got := runRuleWithSourceResolver(t, "DenyListedApi", lookalike); len(got) != 0 {
		t.Errorf("want no finding on a local View class, got %v", got)
	}
}

// RxJava 3 subjects inherit the base type's blocking methods, with that type's message.
func TestDenyListedBlockingApiSubjectUsesBaseTypeMessage(t *testing.T) {
	const src = `package com.example

import io.reactivex.rxjava3.subjects.CompletableSubject
import io.reactivex.rxjava3.subjects.SingleSubject

fun f(single: SingleSubject<Int>, completable: CompletableSubject) {
  single.blockingGet()
  completable.blockingAwait()
}
`
	got := runRuleByName(t, "DenyListedBlockingApi", src)
	if len(got) != 2 {
		t.Fatalf("want two findings, got %v", got)
	}
	if !strings.Contains(got[0].Message, "return this Single,") || !strings.Contains(got[1].Message, "return this Completable, a Disposable to grant control to the caller, or") {
		t.Errorf("want the Single and Completable messages, got %q and %q", got[0].Message, got[1].Message)
	}
}

// A receiver whose type the source does not show abstains, and so does an RxJava 2 type.
func TestDenyListedBlockingApiNeedsRxJava3Receiver(t *testing.T) {
	const src = `package com.example

import io.reactivex.Single
import io.reactivex.rxjava3.core.Observable

fun f(old: Single<Int>, obs: Observable<Int>) {
  old.blockingGet()
  load().blockingGet()
  obs.blockingFirst()
}
`
	if got := runRuleByName(t, "DenyListedBlockingApi", src); len(got) != 1 || got[0].Line != 9 {
		t.Errorf("want one finding, on obs.blockingFirst(), got %v", got)
	}
}

// Kotlin resolves a same-scope function ahead of kotlin.runCatching and an imported top-level function.
func TestDenyListedApiShadowedFunctions(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"stdlib runCatching", "fun f() {\n  runCatching { 1 }\n}\n", 1},
		{"member runCatching", "class C {\n  fun <T> runCatching(block: () -> T) = block()\n  fun f() {\n    runCatching { 1 }\n  }\n}\n", 0},
		{"local runCatching", "fun f() {\n  fun <T> runCatching(block: () -> T) = block()\n  runCatching { 1 }\n}\n", 0},
		{"rxSingle without an import", "fun <T> rxSingle(block: () -> T) = block()\n\nfun f() {\n  rxSingle { 1 }\n}\n", 0},
		{"imported rxSingle", "import kotlinx.coroutines.rx3.rxSingle\n\nfun f() {\n  rxSingle { 1 }\n}\n", 1},
		{"rxSingle with a dispatcher", "import kotlinx.coroutines.Dispatchers\nimport kotlinx.coroutines.rx3.rxSingle\n\nfun f() {\n  rxSingle(Dispatchers.IO) { 1 }\n}\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := runRuleByName(t, "DenyListedApi", "package com.example\n\n"+tc.src); len(got) != tc.want {
				t.Errorf("want %d findings, got %v", tc.want, got)
			}
		})
	}
}

// Classes named like the listed ones but not imported from java.util or java.text are not them, in Kotlin or Java.
func TestDenyListedApiLocalLookalikes(t *testing.T) {
	const kotlin = `package com.example

class Date {
  val time = 0L
  fun getTime() = time
}

object Calendar {
  const val YEAR = 1
  fun getInstance() = this
}

fun f() {
  Date().time
  Date().getTime()
  Calendar.getInstance()
  Calendar.YEAR
}
`
	if got := runRuleByName(t, "DenyListedApi", kotlin); len(got) != 0 {
		t.Errorf("Kotlin: want no finding, got %v", got)
	}
	const java = `package com.example;

class Calendar {
  static final int YEAR = 1;
  static Calendar getInstance() { return new Calendar(); }
}

class LinkedList {}

class J {
  void f() {
    Calendar.getInstance();
    int y = Calendar.YEAR;
    new LinkedList();
  }
}
`
	if got := runRuleByNameOnJava(t, "DenyListedApi", java); len(got) != 0 {
		t.Errorf("Java: want no finding, got %v", got)
	}
}

// Names in comments and strings are not references.
func TestDenyListedApiIgnoresCommentsAndStrings(t *testing.T) {
	const src = `package com.example

import java.util.Calendar

fun f(): String {
  // Calendar.getInstance() and Calendar.YEAR
  return "Calendar.getInstance() Calendar.YEAR"
}
`
	if got := runRuleByName(t, "DenyListedApi", src); len(got) != 0 {
		t.Errorf("want no finding, got %v", got)
	}
}

// Lint matches the class that declares the resolved method: a Kotlin extension or scope function on a Date is not
// one of Date's methods, while a DateFormat method called on a SimpleDateFormat is.
func TestDenyListedApiOnlyDeclaredMembers(t *testing.T) {
	const src = `package com.example

import java.text.SimpleDateFormat
import java.util.Date

fun f(date: Date?, format: SimpleDateFormat) {
  date?.let { it }
  date?.also { }
  format.format(date)
  format.isLenient
  format.javaClass
}
`
	got := runRuleByName(t, "DenyListedApi", src)
	if len(got) != 2 || got[0].Line != 9 || got[1].Line != 10 {
		t.Errorf("want findings on format.format and format.isLenient only, got %v", got)
	}
}

// CodeRabbit on #1829: a gate word is the bare name, a Java variable named like a listed class is a value, a member
// beats the runCatching extension, an aliased constructor is still the listed class, and an inherited
// blockingGet() without a receiver passes the blocking gate.
func TestDenyListedApiReviewEdgeCases(t *testing.T) {
	const spaced = `package com.example

import io.reactivex.rxjava3.core.Observable

fun f(source: Observable<Int>) = source.hide ()
`
	if got := runRuleByName(t, "DenyListedApi", spaced); len(got) != 1 {
		t.Errorf("spaced hide (): want one finding, got %v", got)
	}
	const javaValue = `package com.example;

import java.util.Date;

class J {
  String use(Object Date) { return Date.toString(); }
}
`
	if got := runRuleByNameOnJava(t, "DenyListedApi", javaValue); len(got) != 0 {
		t.Errorf("a parameter named Date: want no finding, got %v", got)
	}
	const member = `package com.example

class Local {
  fun runCatching(block: () -> Unit) = block()
}

fun f(x: Local) = x.runCatching {}
`
	if got := runRuleWithSourceResolver(t, "DenyListedApi", member); len(got) != 0 {
		t.Errorf("a member runCatching: want no finding, got %v", got)
	}
	const alias = `package com.example

import java.util.LinkedList as LL

fun f() = LL<Int>()
`
	if got := runRuleByName(t, "DenyListedApi", alias); len(got) != 1 {
		t.Errorf("an aliased LinkedList constructor: want one finding, got %v", got)
	}
	const inherited = `package com.example;

import io.reactivex.rxjava3.core.Single;
import io.reactivex.rxjava3.core.SingleObserver;

abstract class Cached extends Single<Integer> {
  Integer now() { return blockingGet(); }
}
`
	if got := runRuleByNameOnJava(t, "DenyListedBlockingApi", inherited); len(got) != 1 {
		t.Errorf("an inherited blockingGet(): want one finding, got %v", got)
	}
}

// Orchestrator first pass on #1819: an untyped subject or relay property, navigation receivers the resolver types,
// a same-package class over a star import, implicit receivers, property writes, and a Java View subclass.
func TestDenyListedApiFirstPassReview(t *testing.T) {
	for _, tc := range []struct {
		name, rule string
		sources    map[string]string
		want       int
	}{
		{"subject property hide()", "DenyListedApi", map[string]string{"S.kt": `package com.example

import io.reactivex.rxjava3.core.Observable
import io.reactivex.rxjava3.subjects.BehaviorSubject
import io.reactivex.rxjava3.subjects.PublishSubject
import com.jakewharton.rxrelay3.BehaviorRelay

class Store {
  private val state = BehaviorSubject.createDefault(0)
  private val events = PublishSubject.create<Int>()
  private val relay = BehaviorRelay.create<Int>()
  val a: Observable<Int> get() = state.hide()
  val b: Observable<Int> get() = events.hide()
  val c: Observable<Int> get() = relay.hide()
}
`}, 3},
		{"navigation receiver", "DenyListedApi", map[string]string{"H.kt": `package com.example

import android.content.Context
import android.widget.Button

class Holder(val button: Button)

class Screen(private val holder: Holder, private val buttons: List<Button>) {
  private val button: Button? = null
  fun clear() {
    holder.button.setOnClickListener(null)
    this.button?.setOnClickListener(null)
    buttons[0].setOnClickListener(null)
  }
}
`}, 3},
		{"same-package Date over java.util.*", "DenyListedApi", map[string]string{
			"Date.kt":  "package com.ex\n\nclass Date {\n  fun getTime() = 0L\n}\n\nclass Calendar {\n  companion object {\n    fun getInstance() = Calendar()\n  }\n}\n",
			"Use.kt":   "package com.ex\n\nimport java.util.*\n\nfun f(): Long {\n  val d = Date()\n  Calendar.getInstance()\n  return d.getTime()\n}\n",
			"Use.java": "package com.ex;\n\nimport java.util.*;\n\nclass UseJ {\n  long f() {\n    Date d = new Date();\n    return d.getTime();\n  }\n}\n",
		}, 0},
		{"implicit receivers and a property write", "DenyListedApi", map[string]string{"C.kt": `package com.example

import android.content.Context
import android.view.View
import java.util.Calendar

fun f(millis: Long) {
  val cal = Calendar.getInstance()
  cal.timeInMillis = millis
  Calendar.getInstance().apply { set(Calendar.MONTH, 1) }
}

class Tappable(c: Context) : View(c) {
  init {
    setOnClickListener(null)
  }
}
`}, 6},
		// A Kotlin receiver typed as a Java View subclass is a View: the resolver indexes Java classes (#1885).
		{"Java View subclass (#1885)", "DenyListedApi", map[string]string{
			"JBase.java": "package com.ex;\n\nimport android.content.Context;\nimport android.widget.LinearLayout;\n\npublic class JBase extends LinearLayout {\n  public JBase(Context c) { super(c); }\n}\n",
			"Use.kt":     "package com.ex\n\nfun clear(b: JBase) {\n  b.setOnClickListener(null)\n}\n",
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runRuleOnSourcesWithResolverAll(t, tc.rule, tc.sources)
			if len(got) != tc.want {
				t.Errorf("want %d findings, got %v", tc.want, got)
			}
		})
	}
}

// #1888: a member function of a class in the file's package is not a top-level function, so it shadows nothing
// outside its class; an implicit-receiver property write in apply; a constructor property of a class in another file (reported, #2153);
// and an indexed Map<String, Button> read.
func TestDenyListedApiPostMergeVerification(t *testing.T) {
	for _, tc := range []struct {
		name, rule string
		sources    map[string]string
		want       int
	}{
		{"same-package member setOnClickListener", "DenyListedApi", map[string]string{
			"Fancy.kt": "package com.ex\n\nimport android.content.Context\nimport android.view.View\nimport android.widget.Button\n\nclass Fancy(c: Context) : Button(c) {\n  override fun setOnClickListener(l: View.OnClickListener?) {}\n}\n",
			"Other.kt": "package com.ex\n\nimport android.content.Context\nimport android.view.View\n\nclass Other(c: Context) : View(c) {\n  init {\n    setOnClickListener(null)\n  }\n}\n",
		}, 1},
		{"same-package member runCatching", "DenyListedApi", map[string]string{
			"Svc.kt": "package com.ex\n\nclass Svc {\n  fun runCatching(block: () -> Int): Int = block()\n}\n",
			"Use.kt": "package com.ex\n\nfun f() = runCatching { 1 }\n",
		}, 1},
		{"same-package top-level runCatching still shadows", "DenyListedApi", map[string]string{
			"Fns.kt": "package com.ex\n\nfun <T> runCatching(block: () -> T): T = block()\n",
			"Use.kt": "package com.ex\n\nfun f() = runCatching { 1 }\n",
		}, 0},
		{"implicit-receiver property write", "DenyListedApi", map[string]string{
			"C.kt": "package com.ex\n\nimport java.util.Calendar\n\nfun f() {\n  Calendar.getInstance().apply { timeInMillis = 5 }\n}\n",
		}, 2},
		{"implicit write shadowed by a local, or on another receiver", "DenyListedApi", map[string]string{
			"C.kt": "package com.ex\n\nimport java.util.Calendar\n\nclass Clock {\n  var timeInMillis = 0L\n}\n\n" +
				"fun f(cal: Calendar) {\n  Clock().apply { timeInMillis = 5 }\n  cal.apply {\n    var timeInMillis = 0L\n    timeInMillis = 5\n  }\n}\n",
		}, 0},
		// The resolver records the val/var parameters of a primary constructor as members (#2153), so the type of a
		// constructor property of a class in another file is known; a plain parameter is not a property.
		{"constructor property of a class in another file", "DenyListedApi", map[string]string{
			"B.kt":   "package com.ex\n\nimport android.widget.Button\n\nclass Binding(val root: Button)\n",
			"Use.kt": "package com.ex\n\nfun clear(b: Binding) {\n  b.root.setOnClickListener(null)\n}\n",
		}, 1},
		{"plain constructor parameter is not a property", "DenyListedApi", map[string]string{
			"B.kt":   "package com.ex\n\nimport android.widget.Button\n\nclass Binding(root: Button) {\n  val root: Any = root\n}\n",
			"Use.kt": "package com.ex\n\nfun clear(b: Binding) {\n  b.root.setOnClickListener(null)\n}\n",
		}, 0},
		{"indexed Map<String, Button>", "DenyListedApi", map[string]string{
			"Use.kt": "package com.ex\n\nimport android.widget.Button\n\nfun clear(m: Map<String, Button>) {\n  m[\"x\"]?.setOnClickListener(null)\n}\n",
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runRuleOnSourcesWithResolverAll(t, tc.rule, tc.sources)
			if len(got) != tc.want {
				t.Errorf("want %d findings, got %v", tc.want, got)
			}
		})
	}
}

// #1940 (P2): a private top-level function is visible only in its own file, so one in another file shadows nothing;
// and an implicit receiver's member wins over a top-level function of the package or the file, as Kotlin resolves an
// unqualified call.
func TestDenyListedApiShadowScopes(t *testing.T) {
	const fancyView = "package com.ex\n\nimport android.content.Context\nimport android.view.View\n\n" +
		"class Other(c: Context) : View(c) {\n  init {\n    setOnClickListener(null)\n  }\n}\n"
	for _, tc := range []struct {
		name    string
		sources map[string]string
		want    int
	}{
		{"private top-level runCatching in another file", map[string]string{
			"Fns.kt": "package com.ex\n\nprivate fun <T> runCatching(block: () -> T): T = block()\n",
			"Use.kt": "package com.ex\n\nfun f() = runCatching { 1 }\n",
		}, 1},
		{"private top-level runCatching in the same file still shadows", map[string]string{
			"Use.kt": "package com.ex\n\nprivate fun <T> runCatching(block: () -> T): T = block()\n\nfun f() = runCatching { 1 }\n",
		}, 0},
		{"same-package top-level setOnClickListener, call in a View subclass", map[string]string{
			"Fns.kt":   "package com.ex\n\nfun setOnClickListener(x: Any?) {}\n",
			"Other.kt": fancyView,
		}, 1},
		{"same-file top-level setOnClickListener, call in a View subclass", map[string]string{
			"Other.kt": strings.Replace(fancyView, "class Other", "fun setOnClickListener(x: Any?) {}\n\nclass Other", 1),
		}, 1},
		{"same-package top-level set, call in cal.apply", map[string]string{
			"Fns.kt": "package com.ex\n\nfun set(a: Int, b: Int) {}\n",
			"C.kt":   "package com.ex\n\nimport java.util.Calendar\n\nfun f() {\n  Calendar.getInstance().apply { set(Calendar.MONTH, 1) }\n}\n",
		}, 3}, // getInstance, Calendar.MONTH and set
		{"same-package top-level set, call in apply on a Calendar parameter", map[string]string{
			"Fns.kt": "package com.ex\n\nfun set(a: Int, b: Int) {}\n",
			"C.kt":   "package com.ex\n\nimport java.util.Calendar\n\nfun f(cal: Calendar) {\n  cal.apply { set(1, 2) }\n}\n",
		}, 1},
		{"top-level setOnClickListener, call outside any View", map[string]string{
			"Fns.kt": "package com.ex\n\nfun setOnClickListener(x: Any?) {}\n",
			"Use.kt": "package com.ex\n\nfun f() {\n  setOnClickListener(null)\n}\n",
		}, 0},
		{"a local function still shadows the implicit receiver's member", map[string]string{
			"Other.kt": strings.Replace(fancyView, "  init {\n", "  init {\n    fun setOnClickListener(x: Any?) {}\n", 1),
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runRuleOnSourcesWithResolverAll(t, "DenyListedApi", tc.sources)
			if len(got) != tc.want {
				t.Errorf("want %d findings, got %v", tc.want, got)
			}
		})
	}
}

// #1940 follow-ups. Each fails on the commit before the fix. The recorded parity case
// testdata/slack_lint/denylist_scopes pins what Lint 0.11.1 reports for the same shapes; these add the neighbouring
// cases krit must keep: what still shadows, and receivers krit cannot see into.
func TestDenyListedApiScopeOrder(t *testing.T) {
	const cal = "package com.ex\n\nimport java.util.Calendar\n\n"
	for _, tc := range []struct {
		name    string
		sources map[string]string
		want    int
	}{
		// Top-level functions shadow kotlin.runCatching only when a call without a receiver can reach them.
		{"same-package extension does not shadow a plain call", map[string]string{
			"Fns.kt": "package com.ex\n\nfun <T> String.runCatching(block: () -> T): T = block()\n",
			"Use.kt": "package com.ex\n\nfun f() = runCatching { 1 }\n"}, 1},
		{"same-package extension shadows kotlin's extension", map[string]string{
			"Fns.kt": "package com.ex\n\nfun <T> String.runCatching(block: () -> T): T = block()\n",
			"Use.kt": "package com.ex\n\nfun f() = \"x\".runCatching { 1 }\n"}, 0},
		{"same-file extension shadows kotlin's extension", map[string]string{
			"Use.kt": "package com.ex\n\nfun <T> String.runCatching(block: () -> T): T = block()\n\nfun f() = \"x\".runCatching { 1 }\n"}, 0},
		{"explicitly imported kotlin.runCatching beats a package extension", map[string]string{
			"Fns.kt": "package com.ex\n\nfun <T> String.runCatching(block: () -> T): T = block()\n",
			"Use.kt": "package com.ex\n\nimport kotlin.runCatching\n\nfun f() = \"x\".runCatching { 1 }\n"}, 1},
		{"two-parameter function cannot take one lambda", map[string]string{
			"Fns.kt": "package com.ex\n\nfun runCatching(a: Int, b: Int): Int = a\n",
			"Use.kt": "package com.ex\n\nfun f() = runCatching { 1 }\n"}, 1},
		{"default parameter still takes one lambda", map[string]string{
			"Fns.kt": "package com.ex\n\nfun <T> runCatching(block: () -> T, tag: String = \"\"): T = block()\n",
			"Use.kt": "package com.ex\n\nfun f() = runCatching { 1 }\n"}, 0},
		{"vararg takes one lambda", map[string]string{
			"Use.kt": "package com.ex\n\nfun runCatching(vararg blocks: () -> Int): Int = 0\n\nfun f() = runCatching { 1 }\n"}, 0},
		{"same-file two-parameter function", map[string]string{
			"Use.kt": "package com.ex\n\nprivate fun runCatching(a: Int, b: Int): Int = a\n\nfun f() = runCatching { 1 }\n"}, 1},
		// Import aliases.
		{"alias of kotlin.runCatching", map[string]string{
			"Use.kt": "package com.ex\n\nimport kotlin.runCatching as rc\n\nfun f() = rc { 1 }\n"}, 1},
		{"alias shadowed by a local function", map[string]string{
			"Use.kt": "package com.ex\n\nimport kotlin.runCatching as rc\n\nfun f(): Int {\n  fun rc(b: () -> Int) = b()\n  return rc { 1 }\n}\n"}, 0},
		{"alias of an unlisted function", map[string]string{
			"Use.kt": "package com.ex\n\nimport kotlin.run as rc\n\nfun f() = rc { 1 }\n"}, 0},
		// Implicit receivers, innermost first.
		{"lambda without a receiver passes to the outer apply", map[string]string{
			"C.kt": cal + "fun f(cal: Calendar, xs: List<Long>) {\n  cal.apply { xs.forEach { timeInMillis = it } }\n}\n"}, 1},
		{"implicit property read", map[string]string{
			"C.kt": cal + "fun f(cal: Calendar): Long = cal.run { timeInMillis }\n"}, 1},
		{"implicit read shadowed by a local", map[string]string{
			"C.kt": cal + "fun f(cal: Calendar): Long = cal.run {\n  val timeInMillis = 0L\n  timeInMillis\n}\n"}, 0},
		{"named argument label is not a read", map[string]string{
			"C.kt": cal + "fun g(timeInMillis: Long) = timeInMillis\n\nfun f(cal: Calendar) = cal.run { g(timeInMillis = 1L) }\n"}, 0},
		{"implicit read on a lookalike receiver", map[string]string{
			"C.kt": "package com.ex\n\nclass Clock {\n  val timeInMillis = 0L\n}\n\nfun f(c: Clock) = c.run { timeInMillis }\n"}, 0},
		{"enclosing class member ranks below the apply receiver", map[string]string{
			"C.kt": cal + "class Foo {\n  fun set(a: Int, b: Int) {}\n  fun f(cal: Calendar) {\n    cal.apply { set(1, 2) }\n  }\n  fun g() {\n    set(1, 2)\n  }\n}\n"}, 1},
		{"outer receiver after a source receiver without the member", map[string]string{
			"Fns.kt": "package com.ex\n\nfun set(a: Int, b: Int) {}\n",
			"C.kt":   cal + "class B\n\nfun f(cal: Calendar, b: B) {\n  with(cal) { with(b) { set(1, 2) } }\n}\n"}, 1},
		{"inner source receiver declaring the member", map[string]string{
			"C.kt": cal + "class B {\n  fun set(a: Int, b: Int) {}\n}\n\nfun f(cal: Calendar, b: B) {\n  with(cal) { with(b) { set(1, 2) } }\n}\n"}, 0},
		{"inner receiver of a library type krit cannot see into", map[string]string{
			"C.kt": cal + "import com.lib.Thing\n\nfun f(cal: Calendar, t: Thing) {\n  with(cal) { with(t) { set(1, 2) } }\n}\n"}, 0},
		{"inner receiver extending a library type", map[string]string{
			"C.kt": cal + "import com.lib.Thing\n\nclass B : Thing()\n\nfun f(cal: Calendar, b: B) {\n  with(cal) { with(b) { set(1, 2) } }\n}\n"}, 0},
		{"extension receiver", map[string]string{
			"C.kt": "package com.ex\n\nimport android.view.View\n\nfun View.clear() {\n  setOnClickListener(null)\n}\n"}, 1},
		{"inner View subclass inside a class with the member", map[string]string{
			"C.kt": "package com.ex\n\nimport android.content.Context\nimport android.view.View\n\nclass Outer {\n  fun setOnClickListener(x: Any?) {}\n  inner class In(c: Context) : View(c) {\n    init {\n      setOnClickListener(null)\n    }\n  }\n}\n"}, 1},
		{"nested class does not see the outer receiver", map[string]string{
			"C.kt": cal + "class Outer(val cal: Calendar) {\n  class Nested {\n    fun set(a: Int, b: Int) {}\n    fun f() = set(1, 2)\n  }\n}\n"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runRuleOnSourcesWithResolverAll(t, "DenyListedApi", tc.sources)
			if len(got) != tc.want {
				t.Errorf("want %d findings, got %v", tc.want, got)
			}
		})
	}
}

// denyModuleGraph hands the dispatcher a module graph in which each top-level directory named in deps is a module
// (":" plus its name) that depends on the modules deps lists, transitively.
func denyModuleGraph(deps map[string][]string) func(dir string, d *rules.Dispatcher) {
	return func(dir string, d *rules.Dispatcher) {
		d.SetResourceModulesResolver(func(path string) (string, map[string]bool, bool) {
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return "", nil, true
			}
			name, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
			if _, ok := deps[name]; !ok {
				return "", nil, true
			}
			reached := map[string]bool{}
			queue := []string{name}
			for len(queue) > 0 {
				cur := queue[0]
				queue = queue[1:]
				for _, dep := range deps[cur] {
					if !reached[":"+dep] {
						reached[":"+dep] = true
						queue = append(queue, dep)
					}
				}
			}
			return ":" + name, reached, true
		})
	}
}

// #2153: a same-package top-level function shadows a call only where Kotlin can see it: from the caller's module or
// a module it depends on, and from a test source set only for a call in a test source set.
func TestDenyListedApiModuleAndSourceSetShadow(t *testing.T) {
	const (
		fns    = "package com.ex\n\nfun <T> runCatching(block: () -> T): T = block()\n"
		ext    = "package com.ex\n\nfun <T> String.runCatching(block: () -> T): T = block()\n"
		use    = "package com.ex\n\nfun f() = runCatching { 1 }\n"
		useExt = "package com.ex\n\nfun f() = \"x\".runCatching { 1 }\n"
		main   = "/src/main/kotlin/com/ex/"
		test   = "/src/test/kotlin/com/ex/"
	)
	noDeps := map[string][]string{"alpha": nil, "beta": nil}
	for _, tc := range []struct {
		name    string
		sources map[string]string
		target  string
		graph   map[string][]string
		want    int
	}{
		{"module the caller does not depend on", map[string]string{
			"beta" + main + "Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt", noDeps, 1},
		{"extension in a module the caller does not depend on", map[string]string{
			"beta" + main + "Fns.kt": ext, "alpha" + main + "Use.kt": useExt}, "alpha" + main + "Use.kt", noDeps, 1},
		{"test source set, call in main", map[string]string{
			"alpha" + test + "Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt", nil, 1},
		{"test source set, call in main, with a module graph", map[string]string{
			"alpha" + test + "Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt", noDeps, 1},
		// What still shadows.
		{"module the caller depends on", map[string]string{
			"beta" + main + "Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt",
			map[string][]string{"alpha": {"beta"}, "beta": nil}, 0},
		{"module the caller depends on transitively", map[string]string{
			"beta" + main + "Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt",
			map[string][]string{"alpha": {"gamma"}, "gamma": {"beta"}, "beta": nil}, 0},
		{"same module", map[string]string{
			"alpha" + main + "Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt", noDeps, 0},
		{"test to test", map[string]string{
			"alpha" + test + "Fns.kt": fns, "alpha" + test + "Use.kt": use}, "alpha" + test + "Use.kt", noDeps, 0},
		{"main declaration, call in test", map[string]string{
			"alpha" + main + "Fns.kt": fns, "alpha" + test + "Use.kt": use}, "alpha" + test + "Use.kt", noDeps, 0},
		{"another module without a module graph", map[string]string{
			"beta" + main + "Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt", nil, 0},
		{"declaration outside every module", map[string]string{
			"shared" + main + "Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt", noDeps, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var setup func(string, *rules.Dispatcher)
			if tc.graph != nil {
				setup = denyModuleGraph(tc.graph)
			}
			got := runRuleOnSourcesWithResolverSetup(t, "DenyListedApi", tc.sources, tc.target, setup)
			if len(got) != tc.want {
				t.Errorf("want %d findings, got %v", tc.want, got)
			}
		})
	}
}

// #2229: Bazel test folders, a test/ folder directly under the module folder and configured test paths are test code
// too; default markers such as test-utils/ and benchmark/ are not, and without a recorded project root a folder above
// the project named like a test source set does not make every file test code.
func TestDenyListedApiTestLayoutShadow(t *testing.T) {
	const (
		fns  = "package com.ex\n\nfun <T> runCatching(block: () -> T): T = block()\n"
		use  = "package com.ex\n\nfun f() = runCatching { 1 }\n"
		main = "/src/main/kotlin/com/ex/"
	)
	scanner.InitTestPaths([]string{"/spec/"}, nil)
	t.Cleanup(func() { scanner.InitTestPaths(nil, nil) })
	noDeps := map[string][]string{"alpha": nil, "beta": nil}
	outer := "outer/src/test/proj/"
	for _, tc := range []struct {
		name    string
		sources map[string]string
		target  string
		graph   map[string][]string
		want    int
	}{
		{"Bazel javatests folder, call in main", map[string]string{
			"alpha/javatests/com/ex/Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt", nil, 1},
		{"test folder at the module root, call in main", map[string]string{
			"alpha/test/com/ex/Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt", noDeps, 1},
		{"configured test path, call in main", map[string]string{
			"alpha/spec/com/ex/Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt", nil, 1},
		{"test source set under a test-named outer folder", map[string]string{
			outer + "alpha/src/test/kotlin/com/ex/Fns.kt": fns, outer + "alpha" + main + "Use.kt": use},
			outer + "alpha" + main + "Use.kt", nil, 1},
		{"main caller in a benchmark module sees no unrelated module", map[string]string{
			"beta" + main + "Fns.kt": fns, "benchmark" + main + "Use.kt": use}, "benchmark" + main + "Use.kt",
			map[string][]string{"benchmark": nil, "beta": nil}, 1},
		// What still shadows.
		{"main code of a test-utils module, call in a dependent module", map[string]string{
			"test-utils" + main + "Fns.kt": fns, "testing" + main + "Use.kt": use}, "testing" + main + "Use.kt",
			map[string][]string{"testing": {"test-utils"}, "test-utils": nil}, 0},
		{"main code of a benchmark module, call in a dependent module", map[string]string{
			"benchmark" + main + "Fns.kt": fns, "app" + main + "Use.kt": use}, "app" + main + "Use.kt",
			map[string][]string{"app": {"benchmark"}, "benchmark": nil}, 0},
		{"test folder below the module root", map[string]string{
			"alpha/lib/test/com/ex/Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt", noDeps, 0},
		{"test folder at the module root without a module graph", map[string]string{
			"alpha/test/com/ex/Fns.kt": fns, "alpha" + main + "Use.kt": use}, "alpha" + main + "Use.kt", nil, 0},
		{"main to main under a test-named outer folder", map[string]string{
			outer + "alpha" + main + "Fns.kt": fns, outer + "alpha" + main + "Use.kt": use},
			outer + "alpha" + main + "Use.kt", nil, 0},
		{"Bazel javatests to javatests", map[string]string{
			"alpha/javatests/com/ex/Fns.kt": fns, "alpha/javatests/com/ex/Use.kt": use}, "alpha/javatests/com/ex/Use.kt", noDeps, 0},
		{"main declaration, call in a module-root test folder", map[string]string{
			"beta" + main + "Fns.kt": fns, "alpha/test/com/ex/Use.kt": use}, "alpha/test/com/ex/Use.kt", noDeps, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var setup func(string, *rules.Dispatcher)
			if tc.graph != nil {
				setup = denyModuleGraph(tc.graph)
			}
			got := runRuleOnSourcesWithResolverSetup(t, "DenyListedApi", tc.sources, tc.target, setup)
			if len(got) != tc.want {
				t.Errorf("want %d findings, got %v", tc.want, got)
			}
		})
	}
}
