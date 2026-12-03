package rules_test

import (
	"strings"
	"testing"
)

// Expected lines come from running Android Lint 32.4.1 on the same sources.
func TestUnspecifiedRegisterReceiverFlagJavaLintParity(t *testing.T) {
	got := findingPositions(runRuleByNameOnJava(t, "UnspecifiedRegisterReceiverFlag", `package com.example;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import androidx.core.content.ContextCompat;
public class A extends android.app.Activity {
  BroadcastReceiver r;
  static final String CUSTOM = "com.example.CUSTOM";
  void f(Context c, IntentFilter param) {
    registerReceiver(r, new IntentFilter(Intent.ACTION_BOOT_COMPLETED));
    registerReceiver(r, new IntentFilter("com.example.CUSTOM"));
    registerReceiver(r, new IntentFilter(CUSTOM));
    IntentFilter f = new IntentFilter();
    f.addAction(Intent.ACTION_SCREEN_ON);
    registerReceiver(r, f);
    IntentFilter g = new IntentFilter();
    g.addAction(Intent.ACTION_SCREEN_ON);
    g.addAction("custom.action");
    registerReceiver(r, g);
    registerReceiver(r, param);
    registerReceiver(r, new IntentFilter("x"), Context.RECEIVER_EXPORTED);
    registerReceiver(r, new IntentFilter("x"), Context.RECEIVER_NOT_EXPORTED);
    registerReceiver(r, new IntentFilter("x"), 0);
    registerReceiver(null, new IntentFilter("x"));
    c.registerReceiver(r, new IntentFilter("y"));
    c.registerReceiver(r, new IntentFilter("y"), "perm", null);
    c.registerReceiver(r, new IntentFilter("y"), "perm", null, Context.RECEIVER_EXPORTED);
    ContextCompat.registerReceiver(c, r, new IntentFilter("z"), ContextCompat.RECEIVER_NOT_EXPORTED);
    ContextCompat.registerReceiver(c, r, new IntentFilter("z"), 0);
    Other o = new Other();
    o.registerReceiver(r, new IntentFilter("q"));
  }
}
class Other { void registerReceiver(BroadcastReceiver r, IntentFilter f) {} }
`))
	if want := "12:5,13:5,20:5,21:5,24:5,26:5,27:5"; got != want {
		t.Fatalf("positions = %s, want %s", got, want)
	}
}

func TestUnspecifiedRegisterReceiverFlagKotlinLintParity(t *testing.T) {
	got := findingPositions(runRuleByName(t, "UnspecifiedRegisterReceiverFlag", `package com.example
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
class B : android.app.Activity() {
  val r: BroadcastReceiver? = null
  fun f(c: Context, param: IntentFilter) {
    registerReceiver(r, IntentFilter(Intent.ACTION_BOOT_COMPLETED))
    registerReceiver(r, IntentFilter("com.example.CUSTOM"))
    c.registerReceiver(r, IntentFilter("y"))
    registerReceiver(r, param)
    registerReceiver(r, IntentFilter("x"), Context.RECEIVER_EXPORTED)
    registerReceiver(r, IntentFilter().apply { addAction(Intent.ACTION_SCREEN_ON) })
  }
}
`))
	if want := "10:5,11:5,12:5"; got != want {
		t.Fatalf("positions = %s, want %s", got, want)
	}
}

// #1813 review: an inline filter's addAction calls run inside the registerReceiver call and still count; an action
// that cannot be evaluated is still ignored here, as before.
func TestUnspecifiedRegisterReceiverFlagInlineFilterActions(t *testing.T) {
	got := findingPositions(runRuleByName(t, "UnspecifiedRegisterReceiverFlag", `package com.example
import android.content.BroadcastReceiver
import android.content.Intent
import android.content.IntentFilter
class C : android.app.Activity() {
  val r: BroadcastReceiver? = null
  fun f(action: String) {
    registerReceiver(r, IntentFilter().apply { addAction("com.example.CUSTOM") })
    registerReceiver(r, IntentFilter().apply { addAction(Intent.ACTION_SCREEN_ON) })
    registerReceiver(r, IntentFilter(action))
    registerReceiver(r, IntentFilter().apply { addAction(action) })
  }
}
`))
	if want := "8:5"; got != want {
		t.Fatalf("positions = %s, want %s", got, want)
	}
}

// #1813 review: the addAction calls of a filter registered in an init block or a constructor are read, and an
// addAction on `this.filter` counts for the property, so a custom action added there is reported.
func TestUnspecifiedRegisterReceiverFlagConstructorsAndThisReceiver(t *testing.T) {
	got := findingPositions(runRuleByName(t, "UnspecifiedRegisterReceiverFlag", `package com.example
import android.content.BroadcastReceiver
import android.content.Intent
import android.content.IntentFilter
class C : android.app.Activity() {
  val r: BroadcastReceiver? = null
  private val pf = IntentFilter(Intent.ACTION_SCREEN_OFF)
  init {
    val f = IntentFilter(Intent.ACTION_SCREEN_OFF)
    f.addAction("com.example.CUSTOM")
    registerReceiver(r, f)
    val g = IntentFilter(Intent.ACTION_SCREEN_OFF)
    g.addAction(Intent.ACTION_SCREEN_ON)
    registerReceiver(r, g)
  }
  fun f() {
    this.pf.addAction("com.example.CUSTOM")
    registerReceiver(r, pf)
  }
}
`))
	if want := "11:5,18:5"; got != want {
		t.Fatalf("positions = %s, want %s", got, want)
	}
	got = findingPositions(runRuleByNameOnJava(t, "UnspecifiedRegisterReceiverFlag", `package com.example;
import android.content.BroadcastReceiver;
import android.content.Intent;
import android.content.IntentFilter;
public class J extends android.app.Activity {
  BroadcastReceiver r;
  private final IntentFilter jf = new IntentFilter(Intent.ACTION_SCREEN_OFF);
  public J() {
    IntentFilter f = new IntentFilter(Intent.ACTION_SCREEN_OFF);
    f.addAction("com.example.CUSTOM");
    registerReceiver(r, f);
    IntentFilter g = new IntentFilter(Intent.ACTION_SCREEN_OFF);
    g.addAction(Intent.ACTION_SCREEN_ON);
    registerReceiver(r, g);
  }
  void f() {
    this.jf.addAction("com.example.CUSTOM");
    registerReceiver(r, jf);
  }
}
`))
	if want := "11:5,18:5"; got != want {
		t.Fatalf("java positions = %s, want %s", got, want)
	}
}

// #1813 review: a same-name local in a scope that does not enclose the registration (a lambda, an anonymous class) does
// not hide the outer local the call reads, so its custom action is reported; a local in an enclosing scope is still
// read. A property or field shadowed that way is still resolved to the sibling local, as on main (#1835).
func TestUnspecifiedRegisterReceiverFlagFilterShadowedInSiblingScope(t *testing.T) {
	got := findingPositions(runRuleByName(t, "UnspecifiedRegisterReceiverFlag", `package com.example
import android.content.BroadcastReceiver
import android.content.Intent
import android.content.IntentFilter
class C : android.app.Activity() {
  val r: BroadcastReceiver? = null
  fun f(c: Boolean) {
    val sh = IntentFilter(Intent.ACTION_SCREEN_OFF)
    sh.addAction("com.example.CUSTOM")
    run { val sh = IntentFilter(Intent.ACTION_SCREEN_OFF) }
    registerReceiver(r, sh)
    val outer = IntentFilter(Intent.ACTION_SCREEN_OFF)
    val custom = IntentFilter(Intent.ACTION_SCREEN_OFF)
    custom.addAction("com.example.CUSTOM")
    if (c) {
      registerReceiver(r, outer)
      registerReceiver(r, custom)
    }
  }
}
`))
	if want := "11:5,17:7"; got != want {
		t.Errorf("positions = %s, want %s", got, want)
	}
	got = findingPositions(runRuleByNameOnJava(t, "UnspecifiedRegisterReceiverFlag", `package com.example;
import android.content.BroadcastReceiver;
import android.content.Intent;
import android.content.IntentFilter;
public class J extends android.app.Activity {
  BroadcastReceiver r;
  void f(boolean c) {
    IntentFilter ob = new IntentFilter(Intent.ACTION_SCREEN_OFF);
    ob.addAction("com.example.CUSTOM");
    Runnable task = new Runnable() { public void run() { IntentFilter ob = new IntentFilter(Intent.ACTION_SCREEN_OFF); } };
    registerReceiver(r, ob);
    IntentFilter outer = new IntentFilter(Intent.ACTION_SCREEN_OFF);
    IntentFilter custom = new IntentFilter(Intent.ACTION_SCREEN_OFF);
    custom.addAction("com.example.CUSTOM");
    if (c) {
      registerReceiver(r, outer);
      registerReceiver(r, custom);
    }
  }
}
`))
	if want := "11:5,17:7"; got != want {
		t.Fatalf("java positions = %s, want %s", got, want)
	}
}

// #1835: a private read-only member filter gets its actions from the whole class, so a custom action another member
// adds is reported, and one handed to another function is "an IntentFilter that cannot be inspected by lint", as Lint
// 32.4.1 reports them (recorded on tests/fixtures/android-lint/UnsafeIntentLaunch/property_filter: lines 48 and 58 of
// Registrars.kt). The protected private member and `this.filter` stay silent.
func TestUnspecifiedRegisterReceiverFlagPrivateMemberFilters(t *testing.T) {
	findings := runRuleByName(t, "UnspecifiedRegisterReceiverFlag", `package com.example
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
class Custom(private val c: Context, private val r: BroadcastReceiver) {
  private val filter = IntentFilter(Intent.ACTION_SCREEN_OFF)
  init { filter.addAction("com.example.CUSTOM") }
  fun register() { c.registerReceiver(r, filter) }
}
class Passed(private val c: Context, private val r: BroadcastReceiver) {
  private val filter = IntentFilter(Intent.ACTION_SCREEN_OFF)
  fun register() {
    configure(filter)
    c.registerReceiver(r, filter)
  }
  private fun configure(f: IntentFilter) {}
}
class Protected(private val c: Context, private val r: BroadcastReceiver) {
  private val filter = IntentFilter(Intent.ACTION_SCREEN_OFF)
  init { this.filter.addAction(Intent.ACTION_SCREEN_ON) }
  fun register() {
    c.registerReceiver(r, filter)
    c.registerReceiver(r, this.filter)
  }
}
`)
	if got, want := findingPositions(findings), "9:20,15:5"; got != want {
		t.Fatalf("positions = %s, want %s", got, want)
	}
	if !strings.Contains(findings[0].Message, "registered for com.example.CUSTOM") ||
		!strings.Contains(findings[1].Message, "an IntentFilter that cannot be inspected by lint") {
		t.Fatalf("messages = %q / %q", findings[0].Message, findings[1].Message)
	}
}

// #2126: a bare `filter` that a local, a parameter or a nested class's member binds is another filter, so its
// addAction calls and hand-offs are not the private member's; the member's own registration is judged on its own
// actions. `this.filter.countActions()` is no hand-off, as `filter.countActions()` is not (#2126 P3).
func TestUnspecifiedRegisterReceiverFlagPrivateMemberFilterShadowing(t *testing.T) {
	findings := runRuleByName(t, "UnspecifiedRegisterReceiverFlag", `package com.example
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
class Registrar(private val context: Context, private val r: BroadcastReceiver, private val r2: BroadcastReceiver) {
  private val filter = IntentFilter(Intent.ACTION_SCREEN_OFF)
  fun register() { context.registerReceiver(r, filter) }
  fun other() {
    val filter = IntentFilter("com.example.CUSTOM")
    filter.addAction("com.example.MORE")
    context.registerReceiver(r2, filter)
  }
  fun configure(filter: IntentFilter) { helper(filter) }
  fun loop(filters: List<IntentFilter>) {
    for (filter in filters) { helper(filter) }
  }
  fun lambda(filters: List<IntentFilter>) = filters.forEach { filter -> helper(filter) }
  private fun helper(f: IntentFilter) {}
  class Nested {
    private val filter = IntentFilter("com.example.NESTED")
    fun touch() { helper(filter) }
    private fun helper(f: IntentFilter) {}
  }
}
class Destructured(private val c: Context, private val r: BroadcastReceiver) {
  private val filter = IntentFilter(Intent.ACTION_SCREEN_OFF)
  fun register() { c.registerReceiver(r, filter) }
  fun pair(p: Pair<IntentFilter, Int>) {
    val (filter, n) = p
    helper(filter)
  }
  private fun helper(f: IntentFilter) {}
}
class ThisMember(private val c: Context, private val r: BroadcastReceiver) {
  private val filter = IntentFilter(Intent.ACTION_SCREEN_OFF)
  fun register() {
    val n = this.filter.countActions()
    c.registerReceiver(r, filter)
  }
}
class ThisHandoff(private val c: Context, private val r: BroadcastReceiver) {
  private val filter = IntentFilter(Intent.ACTION_SCREEN_OFF)
  fun register() {
    this.filter.also { helper(it) }
    c.registerReceiver(r, filter)
  }
  private fun helper(f: IntentFilter) {}
}
`)
	// Registrar's own registration (line 8) sees only SCREEN_OFF: protected, silent, while the local's registration
	// is reported for its own filter (line 12). ThisMember is silent; ThisHandoff's filter is no longer inspectable.
	if got, want := findingPositions(findings), "12:5,46:5"; got != want {
		t.Fatalf("positions = %s, want %s", got, want)
	}
}

// The same shadowing rules for a Java private final field (#2126).
func TestUnspecifiedRegisterReceiverFlagPrivateFieldFilterShadowingJava(t *testing.T) {
	got := findingPositions(runRuleByNameOnJava(t, "UnspecifiedRegisterReceiverFlag", `package com.example;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
class Registrar {
  private final Context context;
  private final BroadcastReceiver r;
  private final IntentFilter filter = new IntentFilter(Intent.ACTION_SCREEN_OFF);
  Registrar(Context context, BroadcastReceiver r) { this.context = context; this.r = r; }
  void register() { context.registerReceiver(r, filter); }
  void other() {
    IntentFilter filter = new IntentFilter("com.example.CUSTOM");
    filter.addAction("com.example.MORE");
    context.registerReceiver(r, filter);
  }
  void configure(IntentFilter filter) { helper(filter); }
  void loop(java.util.List<IntentFilter> filters) {
    for (IntentFilter filter : filters) { helper(filter); }
  }
  private void helper(IntentFilter f) {}
}
`))
	// register() sees only the protected SCREEN_OFF; the local's own registration is reported for its filter.
	if want := "15:5"; got != want {
		t.Fatalf("java positions = %s, want %s", got, want)
	}
}
