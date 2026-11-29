package com.example;

import android.os.Build;
import android.webkit.WebView;
import java.util.List;

class JUntypedLoop {
    // A `var` loop variable has its iterable's element type.
    void list(List<WebView> views) {
        if (Build.VERSION.SDK_INT >= 26) {
            for (var webView : views) {
                webView.getWebViewClient();
            }
        }
    }

    void array(WebView[] views) {
        if (Build.VERSION.SDK_INT >= 26) {
            for (var webView : views) {
                webView.getWebViewClient();
            }
        }
    }

    void fakes(List<FakeView> views) {
        if (Build.VERSION.SDK_INT >= 26) {
            for (var webView : views) {
                webView.getWebViewClient();
            }
        }
    }
}
