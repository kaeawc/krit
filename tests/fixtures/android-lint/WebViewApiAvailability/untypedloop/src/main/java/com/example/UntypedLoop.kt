package com.example

import android.os.Build
import android.webkit.WebView

class FakeView {
    fun getWebViewClient(): Any? = null
}

// A loop variable without a declared type has its iterable's element type.
fun list(views: List<WebView>) {
    if (Build.VERSION.SDK_INT >= 26) {
        for (webView in views) {
            webView.getWebViewClient()
        }
    }
}

fun array(views: Array<out WebView>) {
    if (Build.VERSION.SDK_INT >= 26) {
        for (webView in views) {
            webView.getWebViewClient()
        }
    }
}

fun mapValues(byId: Map<String, WebView>) {
    if (Build.VERSION.SDK_INT >= 26) {
        for (webView in byId.values) {
            webView.getWebViewClient()
        }
    }
}

fun nested(grid: List<List<WebView>>) {
    if (Build.VERSION.SDK_INT >= 26) {
        for (row in grid) {
            for (webView in row) {
                webView.getWebViewClient()
            }
        }
    }
}

fun local() {
    val views: MutableList<WebView> = mutableListOf()
    if (Build.VERSION.SDK_INT >= 26) {
        for (webView in views) {
            webView.getWebViewClient()
        }
    }
}

// Elements of another type are not WebViews.
fun fakes(views: List<FakeView>) {
    if (Build.VERSION.SDK_INT >= 26) {
        for (webView in views) {
            webView.getWebViewClient()
        }
    }
}

fun mapKeys(byView: Map<FakeView, WebView>) {
    if (Build.VERSION.SDK_INT >= 26) {
        for (webView in byView.keys) {
            webView.getWebViewClient()
        }
    }
}
