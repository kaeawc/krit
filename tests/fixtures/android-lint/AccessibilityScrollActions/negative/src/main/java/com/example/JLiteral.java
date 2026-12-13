package com.example;

import android.content.Context;
import android.view.View;
import android.view.accessibility.AccessibilityNodeInfo;

public class JLiteral extends View {
    public JLiteral(Context context) {
        super(context);
    }

    @Override
    public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
        super.onInitializeAccessibilityNodeInfo(info);
        info.addAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD);
        // Lint treats a literal class name as null in Java, strings included.
        info.setClassName("android.widget.ScrollView");
    }
}
