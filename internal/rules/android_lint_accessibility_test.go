package rules_test

import "testing"

// Expected positions come from running Android Lint 32.4.1 on the same sources.

func TestNotificationId0KotlinLintParity(t *testing.T) {
	got := findingPositions(runRuleByName(t, "NotificationId0", `package q

import android.app.Notification
import android.app.Service
import android.content.Context
import android.content.Intent
import android.os.IBinder
import androidx.core.app.ServiceCompat

const val TOP_ID = 0
const val NONZERO = 5

class Svc1 : Service() {
    companion object { const val CID = 0 }
    private val FIELD_ID = 0
    private var mutableField = 0
    override fun onBind(i: Intent?): IBinder? = null
    override fun onCreate() {
        startForeground(0, Notification())
        startForeground(0, Notification(), 1)
        startForeground(NONZERO, Notification())
        startForeground(TOP_ID, Notification())
        startForeground(CID, Notification())
        startForeground(FIELD_ID, Notification())
        startForeground(mutableField, Notification())
        this.startForeground(0, Notification())
        startForeground(id = 0, notification = Notification())
        startForeground(notification = Notification(), id = 0)
        val zero = 0
        startForeground(zero, Notification())
        var unchanged = 0
        startForeground(unchanged, Notification())
        startForeground(0x0, Notification())
        startForeground(1 - 1, Notification())
        startForeground((0), Notification())
        startForeground(0L, Notification())
        startForeground(0L.toInt(), Notification())
        startForeground(Companion.CID, Notification())
        startForeground(Svc1.CID, Notification())
        startForeground(compute(), Notification())
        ServiceCompat.startForeground(this, 0, Notification(), 1)
        run { startForeground(0, Notification()) }
        object : Runnable { override fun run() { startForeground(0, Notification()) } }
    }
    fun compute() = 0
    inner class Inner { fun go() { startForeground(0, Notification()) } }
}

class NotService {
    fun startForeground(id: Int, n: Notification) {}
    fun go() {
        startForeground(0, Notification())
    }
    fun go2(s: Service, c: Context) {
        s.startForeground(0, Notification())
        (c as Service).startForeground(0, Notification())
    }
}
`))
	if want := "19:25,20:25,22:25,23:25,24:25,26:30,27:30,30:25,32:25,33:25,34:25,35:25,37:25,38:25,39:25,42:31,43:66,46:52,55:27,56:40"; got != want {
		t.Errorf("NotificationId0 positions = %s, want %s", got, want)
	}
}

func TestNotificationId0JavaLintParity(t *testing.T) {
	got := findingPositions(runRuleByNameOnJava(t, "NotificationId0", `package q;

import android.app.Notification;
import android.app.Service;
import android.content.Intent;
import android.os.IBinder;

public class J extends Service {
    static final int ZERO = 0;
    final int inst = 0;
    int mut = 0;
    @Override public IBinder onBind(Intent i) { return null; }
    @Override public void onCreate() {
        startForeground(0, new Notification());
        startForeground(ZERO, new Notification());
        startForeground(J.ZERO, new Notification());
        startForeground(inst, new Notification());
        startForeground(mut, new Notification());
        this.startForeground(0, new Notification());
        startForeground(5, new Notification());
        int z = 0;
        startForeground(z, new Notification());
        startForeground(0L, new Notification());
        new Runnable() { public void run() { startForeground(0, new Notification()); } };
    }
    static class Plain {
        void startForeground(int id, Notification n) {}
        void go() { startForeground(0, null); }
    }
}
`))
	if want := "14:25,15:25,16:25,17:25,19:30,22:25,24:62"; got != want {
		t.Errorf("NotificationId0 positions = %s, want %s", got, want)
	}
}

func TestGetContentDescriptionOverrideKotlinLintParity(t *testing.T) {
	got := findingPositions(runRuleByName(t, "GetContentDescriptionOverride", `package q

import android.content.Context
import android.view.View
import android.widget.ImageButton
import android.widget.LinearLayout
import android.widget.TextView

open class MyView(c: Context) : View(c) {
    override fun getContentDescription(): CharSequence = "x"
    companion object { fun getContentDescription(): CharSequence = "comp" }
}
class MyView2(c: Context) : MyView(c) {
    override fun getContentDescription(): CharSequence = "y"
}
class MyTv(c: Context) : TextView(c) {
    override fun getContentDescription(): CharSequence? = null
    fun getContentDescription(x: Int): CharSequence? = null
}
class MyButton(c: Context) : ImageButton(c) {
    override fun getContentDescription(): CharSequence = "b"
}
interface Marker
class Row(c: Context) : LinearLayout(c), Marker {
    override fun getContentDescription(): CharSequence = "row"
}
class NotAView : Marker {
    fun getContentDescription(): CharSequence = "n"
}
class Wrapper(val c: Context) {
    val v = object : View(c) {
        override fun getContentDescription(): CharSequence = "anon"
    }
    inner class InnerView : View(c) {
        override fun getContentDescription(): CharSequence = "inner"
    }
    fun notView() = object : Any() { fun getContentDescription(): CharSequence = "q" }
}
`))
	if want := "10:18,14:18,17:18,21:18,25:18,32:22,35:22"; got != want {
		t.Errorf("GetContentDescriptionOverride positions = %s, want %s", got, want)
	}
}

func TestGetContentDescriptionOverrideJavaLintParity(t *testing.T) {
	got := findingPositions(runRuleByNameOnJava(t, "GetContentDescriptionOverride", `package q;

import android.content.Context;
import android.view.View;
import android.widget.FrameLayout;

public class J extends FrameLayout {
    public J(Context c) { super(c); }
    @Override public CharSequence getContentDescription() { return "j"; }
    public CharSequence getContentDescription(int x) { return "jx"; }
    public static class W extends J {
        public W(Context c) { super(c); }
        @Override public CharSequence getContentDescription() { return "w"; }
    }
    static class NotView { public CharSequence getContentDescription() { return ""; } }
    void g(Context c) {
        View v = new View(c) {
            @Override public CharSequence getContentDescription() { return "anon"; }
        };
    }
}
`))
	if want := "9:35,13:39,18:43"; got != want {
		t.Errorf("GetContentDescriptionOverride positions = %s, want %s", got, want)
	}
}

func TestAccessibilityWindowStateChangedEventKotlinLintParity(t *testing.T) {
	got := findingPositions(runRuleByName(t, "AccessibilityWindowStateChangedEvent", `package q

import android.content.Context
import android.view.View
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED

const val EV = 32

class Acc(c: Context) : View(c) {
    val member = 32
    companion object { const val CE = 32 }
    override fun dispatchPopulateAccessibilityEvent(e: AccessibilityEvent): Boolean {
        e.eventType = AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED
        val t = TYPE_WINDOW_STATE_CHANGED
        return true
    }
    override fun onPopulateAccessibilityEvent(e: AccessibilityEvent) {
        e.eventType = AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED
    }
    override fun onInitializeAccessibilityEvent(e: AccessibilityEvent) {
        e.eventType = AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED
    }
    fun send(v: View) {
        sendAccessibilityEvent(32)
        sendAccessibilityEvent(AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED)
        sendAccessibilityEvent(TYPE_WINDOW_STATE_CHANGED)
        this.sendAccessibilityEvent(32)
        super.sendAccessibilityEvent(32)
        sendAccessibilityEvent(AccessibilityEvent.TYPE_VIEW_CLICKED)
        sendAccessibilityEvent(8 * 4)
        val k = 32
        sendAccessibilityEvent(k)
        var m = 32
        sendAccessibilityEvent(m)
        sendAccessibilityEvent(EV)
        sendAccessibilityEvent(CE)
        sendAccessibilityEvent(Companion.CE)
        sendAccessibilityEvent(member)
        sendAccessibilityEvent(32.toInt())
        val n = 1
        sendAccessibilityEvent(n)
        sendAccessibilityEventUnchecked(AccessibilityEvent.obtain(32))
        v.sendAccessibilityEvent(32)
        (v as View).sendAccessibilityEvent(AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED)
        val w = View(context)
        w.sendAccessibilityEvent(32)
    }
    inner class Helper { fun f() { sendAccessibilityEvent(32) } }
}

class NotView {
    fun sendAccessibilityEvent(i: Int) {}
    fun f() { sendAccessibilityEvent(32) }
}

class Other(c: Context) : View(c) {
    override fun onPopulateAccessibilityEvent(e: AccessibilityEvent) {
        e.eventType = AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED
    }
}

class NotViewPopulate {
    fun onPopulateAccessibilityEvent(e: AccessibilityEvent) {
        e.eventType = AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED
    }
}
`))
	if want := "14:42,15:17,19:42,25:9,26:9,27:9,28:9,29:9,31:9,33:9,36:9,37:9,38:9,39:9,40:9,44:9,45:9,47:9,49:36,59:42"; got != want {
		t.Errorf("AccessibilityWindowStateChangedEvent positions = %s, want %s", got, want)
	}
}

func TestAccessibilityWindowStateChangedEventJavaLintParity(t *testing.T) {
	got := findingPositions(runRuleByNameOnJava(t, "AccessibilityWindowStateChangedEvent", `package q;

import android.content.Context;
import android.view.View;
import android.view.accessibility.AccessibilityEvent;

public class Jw extends View {
    public Jw(Context c) { super(c); }
    static final int SF = 32;
    @Override public boolean dispatchPopulateAccessibilityEvent(AccessibilityEvent e) {
        e.setEventType(AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED);
        return true;
    }
    @Override public void onInitializeAccessibilityEvent(AccessibilityEvent e) {
        e.setEventType(AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED);
    }
    void f(View o) {
        sendAccessibilityEvent(AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED);
        sendAccessibilityEvent(32);
        sendAccessibilityEvent(SF);
        sendAccessibilityEvent(Jw.SF);
        o.sendAccessibilityEvent(32);
        super.sendAccessibilityEvent(32);
        this.sendAccessibilityEvent(32);
        Jw.this.sendAccessibilityEvent(32);
        final int fl = 32;
        sendAccessibilityEvent(fl);
        int nf = 32;
        sendAccessibilityEvent(nf);
        sendAccessibilityEvent(AccessibilityEvent.TYPE_VIEW_CLICKED);
    }
    static class NotView {
        void sendAccessibilityEvent(int i) {}
        void f() { sendAccessibilityEvent(32); }
    }
}
`))
	if want := "11:43,18:9,19:9,20:9,21:9,22:9,23:9,24:9,25:9,27:9"; got != want {
		t.Errorf("AccessibilityWindowStateChangedEvent positions = %s, want %s", got, want)
	}
}

func TestAccessibilityFocusKotlinLintParity(t *testing.T) {
	got := findingPositions(runRuleByName(t, "AccessibilityFocus", `package q

import android.content.Context
import android.os.Bundle
import android.view.View
import android.view.accessibility.AccessibilityNodeInfo

class Foc(c: Context) : View(c) {
    fun f(v: View, info: AccessibilityNodeInfo) {
        performAccessibilityAction(64, null)
        performAccessibilityAction(AccessibilityNodeInfo.ACTION_ACCESSIBILITY_FOCUS, null)
        performAccessibilityAction(AccessibilityNodeInfo.ACTION_CLICK, null)
        performAccessibilityAction(AccessibilityNodeInfo.ACTION_ACCESSIBILITY_FOCUS or 1, Bundle())
        this.performAccessibilityAction(64, Bundle())
        super.performAccessibilityAction(64, Bundle())
        performAccessibilityAction(0x40, null)
        performAccessibilityAction(32 + 32, null)
        v.performAccessibilityAction(64, null)
        (v as View).performAccessibilityAction(64, null)
        info.performAction(AccessibilityNodeInfo.ACTION_ACCESSIBILITY_FOCUS)
        v.performAccessibilityAction(AccessibilityNodeInfo.ACTION_CLICK, null)
    }
}

class NotView {
    fun performAccessibilityAction(a: Int, b: Bundle?) {}
    fun f() { performAccessibilityAction(64, null) }
}
`))
	if want := "10:9,11:9,13:9,14:9,15:9,16:9,17:9,18:9,19:9"; got != want {
		t.Errorf("AccessibilityFocus positions = %s, want %s", got, want)
	}
}

func TestAccessibilityFocusJavaLintParity(t *testing.T) {
	got := findingPositions(runRuleByNameOnJava(t, "AccessibilityFocus", `package q;

import android.content.Context;
import android.os.Bundle;
import android.view.View;
import android.view.accessibility.AccessibilityNodeInfo;

public class Jf extends View {
    public Jf(Context c) { super(c); }
    void f(View o, AccessibilityNodeInfo info) {
        performAccessibilityAction(AccessibilityNodeInfo.ACTION_ACCESSIBILITY_FOCUS, null);
        o.performAccessibilityAction(64, new Bundle());
        super.performAccessibilityAction(64, null);
        performAccessibilityAction(AccessibilityNodeInfo.ACTION_CLICK, null);
        info.performAction(AccessibilityNodeInfo.ACTION_ACCESSIBILITY_FOCUS);
    }
}
`))
	if want := "11:9,12:9,13:9"; got != want {
		t.Errorf("AccessibilityFocus positions = %s, want %s", got, want)
	}
}

func TestGetContentDescriptionOverrideCrossFileBases(t *testing.T) {
	findings := runRuleByNameMultiFile(t, "GetContentDescriptionOverride", map[string]string{
		"Base.kt": `package q

import android.content.Context
import android.view.View
import android.widget.FrameLayout

open class BaseView(c: Context) : View(c)
open class BaseGroup<T>(c: Context) : FrameLayout(c)
open class Plain
`,
		"Derived.kt": `package q

import android.content.Context

class D1(c: Context) : BaseView(c) {
    override fun getContentDescription(): CharSequence = "d1"
}
class D2(c: Context) : BaseGroup<String>(c) {
    override fun getContentDescription(): CharSequence = "d2"
}
class D3 : Plain() {
    fun getContentDescription(): CharSequence = "d3"
}
`,
	})
	if got, want := findingPositions(findings), "6:18,9:18"; got != want {
		t.Errorf("positions = %s, want %s", got, want)
	}
}

func TestAccessibilityWindowStateChangedEventIgnoresOtherEventTypes(t *testing.T) {
	findings := runRuleByName(t, "AccessibilityWindowStateChangedEvent", `package q

import android.content.Context
import android.view.View
import android.view.accessibility.AccessibilityEvent

class V(c: Context) : View(c) {
    override fun onPopulateAccessibilityEvent(e: AccessibilityEvent) {
        e.eventType = Other.TYPE_WINDOW_STATE_CHANGED
        e.eventType = AccessibilityEvent.TYPE_VIEW_CLICKED
    }
    fun f() {
        sendAccessibilityEvent(Other.TYPE_WINDOW_STATE_CHANGED)
        sendAccessibilityEvent(AccessibilityEvent.TYPE_ANNOUNCEMENT)
    }
}

object Other { const val TYPE_WINDOW_STATE_CHANGED = 1 }
`)
	if len(findings) != 0 {
		t.Errorf("got %s, want no findings", findingPositions(findings))
	}
}

// AccessibilityScrollActions: the sources and the expected lines of the Kotlin and Java cases below are those of
// Android Lint's AccessibilityViewScrollActionsDetectorTest, which runs the real detector; Lint reports at the start
// of the onInitializeAccessibilityNodeInfo declaration, annotations included.

func TestAccessibilityScrollActionsKotlinClassNameOverrides(t *testing.T) {
	init := `
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    super.onInitializeAccessibilityNodeInfo(info)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD)
  }
`
	got := findingPositions(runRuleByName(t, "AccessibilityScrollActions", `package com.my.app

import android.content.Context
import android.view.View
import android.view.accessibility.AccessibilityNodeInfo
import android.widget.ScrollView

class MyView(context: Context) : View(context) {`+init+`
  override fun getAccessibilityClassName(): CharSequence {
    return ScrollView::class.java.name
  }
}

class MyView2(context: Context) : View(context) {`+init+`
  override fun getAccessibilityClassName(): CharSequence {
    return ScrollView::class.java.canonicalName!!
  }
}

class MyView3(context: Context) : View(context) {`+init+`
  override fun getAccessibilityClassName(): CharSequence {
    return "CustomScrollView"
  }
}

class MyView4(context: Context) : View(context) {`+init+`
  override fun getAccessibilityClassName(): CharSequence = ScrollView::class.java.name
}

class MyView5(context: Context) : View(context) {`+init+`
  override fun getAccessibilityClassName(): CharSequence = "CustomScrollView"
}

class MyView6(context: Context) : View(context) {`+init+`
  // No warning.
  override fun getAccessibilityClassName(): CharSequence = "MyView"
}
`))
	if want := "9:3,21:3,33:3,45:3,55:3"; got != want {
		t.Errorf("AccessibilityScrollActions positions = %s, want %s", got, want)
	}
}

func TestAccessibilityScrollActionsJavaClassNameOverrides(t *testing.T) {
	got := findingPositions(runRuleByNameOnJava(t, "AccessibilityScrollActions", `package com.my.app;

import android.content.Context;
import android.view.View;
import android.view.accessibility.AccessibilityNodeInfo;
import android.widget.ScrollView;

public class MyViewJava extends View {
    public MyViewJava(Context context) {
        super(context);
    }

    @Override
    public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        super.onInitializeAccessibilityNodeInfo(info);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD);
    }

    @Override
    public CharSequence getAccessibilityClassName() {
        return "CustomScrollView";
    }
}

class MyViewJava2 extends View {
    public MyViewJava2(Context context) {
        super(context);
    }

    @Override
    public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        super.onInitializeAccessibilityNodeInfo(info);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD);
    }

    @Override
    public CharSequence getAccessibilityClassName() {
        return ScrollView.class.getName();
    }
}

class MyViewJava3 extends View {
    public MyViewJava3(Context context) {
        super(context);
    }

    @Override
    public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        super.onInitializeAccessibilityNodeInfo(info);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD);
    }

    @Override
    public CharSequence getAccessibilityClassName() {
        return ScrollView.class.getCanonicalName();
    }
}

class MyViewJava4 extends View {
    public MyViewJava3(Context context) {
        super(context);
    }

    @Override
    public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        super.onInitializeAccessibilityNodeInfo(info);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD);
    }

    @Override
    public CharSequence getAccessibilityClassName() {
        // No warning.
        return "MyView";
    }
}
`))
	if want := "13:5,31:5,49:5"; got != want {
		t.Errorf("AccessibilityScrollActions positions = %s, want %s", got, want)
	}
}

func TestAccessibilityScrollActionsKotlinNodeInfoSignals(t *testing.T) {
	cases := []struct {
		name, src, want string
	}{
		{"no scroll view signal", `class MyView(context: Context) : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    super.onInitializeAccessibilityNodeInfo(info)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD)
  }
}
`, ""},
		{"collection info", `class MyView(context: Context) : View(context) {

  var collectionInfo: AccessibilityNodeInfo.CollectionInfo? = null

  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    super.onInitializeAccessibilityNodeInfo(info)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD)
    info.collectionInfo = collectionInfo
  }
}

class MyView2(context: Context) : View(context) {

  var collectionInfo: AccessibilityNodeInfo.CollectionInfo? = null

  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    super.onInitializeAccessibilityNodeInfo(info)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD)
    // No warning if set to null.
    info.collectionInfo = null
  }
}
`, "12:3"},
		{"class name", `class MyView(context: Context) : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    super.onInitializeAccessibilityNodeInfo(info)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD)
    info.className = "ScrollView"
  }
}

class MyView2(context: Context) : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    super.onInitializeAccessibilityNodeInfo(info)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD)
    info.className = ScrollView::class.java.name
  }
}

class MyView3(context: Context) : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    super.onInitializeAccessibilityNodeInfo(info)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD)
    // No warning if set to null.
    info.className = null
  }
}

class MyView3(context: Context) : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    super.onInitializeAccessibilityNodeInfo(info)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD)
    // No warning if the name does not contain "ScrollView".
    info.className = "MyView"
  }
}
`, "9:3,18:3"},
		{"up action present", `class MyView(context: Context) : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    super.onInitializeAccessibilityNodeInfo(info)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD)
    // Even a single up/down/left/right is sufficient to avoid the warning, although up and
    // down or left and right is more likely.
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_UP)

    info.className = "ScrollView"
  }
}
`, ""},
		{"int addAction overload", `class MyView(context: Context) : View(context) {

  var collectionInfo: AccessibilityNodeInfo.CollectionInfo? = null

  @Suppress("DEPRECATION")
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    super.onInitializeAccessibilityNodeInfo(info)
    // Here, ACTION_SCROLL_{FORWARD,BACKWARD} is an int constant, not a field containing a
    // reference to an object. This overload of addAction is deprecated, but we still want
    // to report the warning.
    info.addAction(AccessibilityNodeInfo.ACTION_SCROLL_FORWARD)
    info.addAction(AccessibilityNodeInfo.ACTION_SCROLL_BACKWARD)
    info.collectionInfo = collectionInfo
  }
}
`, "12:3"},
		{"escaped", `class MyView(context: Context) : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    super.onInitializeAccessibilityNodeInfo(info)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD)
    // No warning because info escapes.
    foo(info)
  }

  abstract fun foo(info: AccessibilityNodeInfo)

  override fun getAccessibilityClassName(): CharSequence = ScrollView::class.java.name

}
`, ""},
		// The cases below are krit's own.
		{"int literal action and setter calls", `class MyView(context: Context) : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    info.addAction(4096)
    info.addAction(1 shl 13)
    info.setClassName(ScrollView::class.java.name)
  }
}
`, "9:3"},
		{"ScrollView subclass", `class MyScroll(context: Context) : ScrollView(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.className = "ScrollView"
  }
}
`, ""},
		{"not a view", `class Plain {
  fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.className = "ScrollView"
  }
}
`, ""},
		{"scope function hands info to a lambda", `class MyView(context: Context) : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.apply { addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_UP) }
    info.className = "ScrollView"
  }
}
`, ""},
		{"shadowed parameter", `class MyView(context: Context) : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    listOf(1).forEach { info -> println(info) }
    info.className = "ScrollView"
  }
}
`, ""},
		{"passed to a helper", `class MyView(context: Context) : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.className = "ScrollView"
    addVerticalActions(info)
  }
  private fun addVerticalActions(i: AccessibilityNodeInfo) {}
}
`, ""},
		{"anonymous view", `fun make(context: Context): View = object : View(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD)
    info.className = "android.widget.ScrollView"
  }
}
`, "9:3"},
	}
	header := `package com.my.app

import android.content.Context
import android.view.View
import android.view.accessibility.AccessibilityNodeInfo
import android.widget.ScrollView

`
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := findingPositions(runRuleByName(t, "AccessibilityScrollActions", header+tc.src))
			if got != tc.want {
				t.Errorf("AccessibilityScrollActions positions = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAccessibilityScrollActionsLookalikeNodeInfo(t *testing.T) {
	got := findingPositions(runRuleByName(t, "AccessibilityScrollActions", `package com.my.app

import android.content.Context
import android.view.View

class AccessibilityNodeInfo {
  fun addAction(a: Any) {}
  var className: CharSequence? = null
  object AccessibilityAction { val ACTION_SCROLL_FORWARD = 1 }
}

open class Base(context: Context) : View(context) {
  open fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {}
}

class MyView(context: Context) : Base(context) {
  override fun onInitializeAccessibilityNodeInfo(info: AccessibilityNodeInfo) {
    info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD)
    info.className = "ScrollView"
  }
}
`))
	if got != "" {
		t.Errorf("AccessibilityScrollActions positions = %q, want none", got)
	}
}

func TestAccessibilityScrollActionsJavaNodeInfoSignals(t *testing.T) {
	got := findingPositions(runRuleByNameOnJava(t, "AccessibilityScrollActions", `package com.my.app;

import android.content.Context;
import android.view.View;
import android.view.accessibility.AccessibilityNodeInfo;
import android.widget.ScrollView;

class Collection extends View {
    Collection(Context c) { super(c); }
    AccessibilityNodeInfo.CollectionInfo collectionInfo;

    public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        info.addAction(AccessibilityNodeInfo.ACTION_SCROLL_FORWARD);
        info.setCollectionInfo(collectionInfo);
    }
}

class ClassLiteral extends View {
    ClassLiteral(Context c) { super(c); }

    @Override
    public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        super.onInitializeAccessibilityNodeInfo(info);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD);
        info.setClassName(ScrollView.class.getName());
    }
}

// Lint skips a literal class name in Java ("assume this is null"), strings included.
class StringLiteral extends View {
    StringLiteral(Context c) { super(c); }

    @Override
    public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD);
        info.setClassName("android.widget.ScrollView");
    }
}

class WithDown extends View {
    WithDown(Context c) { super(c); }

    @Override
    public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_DOWN);
        info.setClassName(ScrollView.class.getName());
    }
}

class Escapes extends View {
    Escapes(Context c) { super(c); }
    static void more(AccessibilityNodeInfo i) {}

    @Override
    public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD);
        info.setClassName(ScrollView.class.getName());
        more(info);
    }
}

class Scroller extends ScrollView {
    Scroller(Context c) { super(c); }

    @Override
    public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD);
        info.setClassName(ScrollView.class.getName());
    }
}
`))
	if want := "12:5,21:5"; got != want {
		t.Errorf("AccessibilityScrollActions positions = %s, want %s", got, want)
	}
}
