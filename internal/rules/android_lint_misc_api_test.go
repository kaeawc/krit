package rules

import "testing"

func TestSamRemoveMethodNames(t *testing.T) {
	for name, want := range map[string]bool{
		"remove": true, "removeListener": true, "unregisterReceiver": true, "stop": true, "stopListening": true,
		"removed": false, "removedNotify": false, "stopped": false, "add": false,
	} {
		if got := samIsRemoveMethodName(name); got != want {
			t.Errorf("samIsRemoveMethodName(%q) = %v, want %v", name, got, want)
		}
	}
	for name, want := range map[string]string{
		"remove": "add", "removeAll": "add", "removeCallbacks": "postDelayed", "unregister": "register",
		"removeOnClickListener": "addOnClickListener", "unregisterReceiver": "registerReceiver", "stopScan": "startScan",
	} {
		if got := samPairedName(name); got != want {
			t.Errorf("samPairedName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestSamTables(t *testing.T) {
	if lintSamInterfaces["java.lang.Runnable"] != "Runnable" ||
		lintSamInterfaces["android.view.ViewTreeObserver.OnGlobalLayoutListener"] != "OnGlobalLayoutListener" {
		t.Error("Runnable and OnGlobalLayoutListener should be SAM interfaces printed by their simple names")
	}
	found := false
	for _, e := range lintSamRemovals["removeCallbacks"] {
		found = found || (e.Class == "android.os.Handler" && e.Params == 1 && e.Param == 0 && e.Sam == "java.lang.Runnable")
	}
	if !found {
		t.Error("Handler.removeCallbacks(Runnable) is missing from lintSamRemovals")
	}
	if !samRunnableOwner("android.widget.TextView") || samRunnableOwner("java.util.ArrayList") {
		t.Error("View subclasses own Runnable removals; other classes do not")
	}
}

func TestViewClassForTag(t *testing.T) {
	for tag, want := range map[string]string{
		"TextView": "android.widget.TextView", "View": "android.view.View", "WebView": "android.webkit.WebView",
		"android.widget.Button": "android.widget.Button", "SurfaceView": "android.view.SurfaceView",
	} {
		if got, ok := viewClassForTag(tag); !ok || got != want {
			t.Errorf("viewClassForTag(%q) = %q %v, want %q", tag, got, ok, want)
		}
	}
	for _, tag := range []string{"String", "androidx.appcompat.widget.AppCompatTextView", "com.example.MyView"} {
		if _, ok := viewClassForTag(tag); ok {
			t.Errorf("viewClassForTag(%q) should not be known", tag)
		}
	}
	if !viewClassExtends("android.widget.EditText", "android.widget.TextView") || viewClassExtends("android.widget.TextView", "android.widget.ImageView") {
		t.Error("EditText extends TextView; TextView does not extend ImageView")
	}
	if !viewClassUnknownIsNotView("String") || !viewClassUnknownIsNotView("java.lang.String") || viewClassUnknownIsNotView("com.example.MyView") {
		t.Error("an unknown simple name or a java class is no view; a project class is not judged")
	}
}
