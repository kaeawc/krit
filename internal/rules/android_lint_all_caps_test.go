package rules_test

import (
	"reflect"
	"testing"
)

// The first layout and strings file are Lint's own AllCapsDetectorTest.testAllCaps input; Lint reports
// res/layout/constraint.xml:12 at the textAllCaps attribute. The extra layout pins the cases krit skips.
func TestAllCapsLintParity(t *testing.T) {
	files := map[string]string{
		"layout/constraint.xml": `<?xml version="1.0" encoding="utf-8"?>
<merge xmlns:android="http://schemas.android.com/apk/res/android"
    xmlns:tools="http://schemas.android.com/tools"
    xmlns:app="http://schemas.android.com/apk/res-auto">
    <Button
        android:text="@string/plain"
        android:textAllCaps="true"
        android:layout_width="wrap_content"
        android:layout_height="wrap_content" />
    <Button
        android:text="@string/has_markup"
        android:textAllCaps="true"
        android:layout_width="wrap_content"
        android:layout_height="wrap_content" />
    <Button
        android:text="@string/has_markup"
        android:textAllCaps="false"
        android:layout_width="wrap_content"
        android:layout_height="wrap_content" />
    <Button
        android:text="@string/has_markup"
        android:textAllCaps="true"
        tools:ignore="AllCaps"
        android:layout_width="wrap_content"
        android:layout_height="wrap_content" />
</merge>`,
		"layout/extra.xml": `<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android"
    android:layout_width="match_parent"
    android:layout_height="match_parent">
    <TextView android:text="@string/placeholder" android:textAllCaps="true" />
    <TextView android:text="@android:string/ok" android:textAllCaps="true" />
    <TextView android:text="@string/has_markup" android:textAllCaps="TRUE" />
    <TextView android:text="@string/translated_markup" android:textAllCaps="true" />
    <TextView android:text="@string/escaped" android:textAllCaps="true" />
    <TextView android:text="@string/missing" android:textAllCaps="true" />
    <TextView android:text="Literal &lt;b&gt;text&lt;/b&gt;" android:textAllCaps="true" />
    <TextView android:textAllCaps="true" android:text="@string/italic" />
</LinearLayout>`,
		"values/strings.xml": `<resources xmlns:xliff="urn:oasis:names:tc:xliff:document:1.2">
    <string name="plain">Home Sample</string>
    <string name="has_markup">This is <b>bold</b></string>
    <string name="placeholder">Hello <xliff:g id="name">%s</xliff:g></string>
    <string name="translated_markup">Plain</string>
    <string name="escaped">Not &lt;b>bold&lt;/b></string>
    <string name="italic">An <i>italic</i> word</string>
</resources>`,
		"values-fr/strings.xml": `<resources>
    <string name="translated_markup">Pas <b>gras</b></string>
</resources>`,
	}
	want := []string{"layout/constraint.xml:12:9", "layout/extra.xml:11:15"}
	if got := resourcePositions(t, "AllCaps", files); !reflect.DeepEqual(got, want) {
		t.Fatalf("positions:\n got  %v\n want %v", got, want)
	}
}
