package com.example

import android.content.Context
import android.content.Intent
import android.graphics.Color
import android.net.Uri
import android.text.Spanned
import android.view.View
import android.view.View.GONE
import android.view.ViewGroup
import androidx.core.text.HtmlCompat

class More(private val context: Context) {
    private val url: String = "https://example.com"
    private lateinit var late: String
    private var mutable: String = "x"
    private val nullableProp: String? = null

    fun childIndex(g: ViewGroup, v: View) = g.indexOfChild(v) != -1
    fun childIndexGe(g: ViewGroup, v: View) = g.indexOfChild(v) >= 0
    fun spannedHtml(spanned: Spanned) = HtmlCompat.toHtml(spanned, HtmlCompat.TO_HTML_PARAGRAPH_LINES_CONSECUTIVE)
    fun spannedHtmlIndividual(spanned: Spanned) = HtmlCompat.toHtml(spanned, HtmlCompat.TO_HTML_PARAGRAPH_LINES_INDIVIDUAL)

    fun platformLocal(intent: Intent): Uri {
        val s = intent.getStringExtra("x")
        return Uri.parse(s)
    }
    fun property() = Uri.parse(url)
    fun lateProperty() = Uri.parse(late)
    fun mutableProperty() = Uri.parse(mutable)
    fun nullableProperty() = Uri.parse(nullableProp)
    fun trimmed(s: String) = Uri.parse(s.trim())
    fun resource() = Uri.parse(context.getString(1))
    fun cast(o: Any) = Uri.parse(o as String)
    fun elvisReturn(n: String?): Uri {
        val s = n ?: return Uri.EMPTY
        return Uri.parse(s)
    }
    fun earlyReturn(n: String?): Uri? {
        if (n == null) return null
        return Uri.parse(n)
    }
    fun requireNotNullCall(n: String?) = Uri.parse(requireNotNull(n))
    fun inferredLocal(s: String): Uri {
        val t = s + "/path"
        return Uri.parse(t)
    }
    fun varLocal(): Uri {
        var t = "a"
        t = "b"
        return Uri.parse(t)
    }
    fun javaConstant() = Uri.parse(Intent.ACTION_VIEW)
    fun colorAlphaInt(c: Int) = Color.alpha(c)

    fun notVisible(v: View) = v.visibility != View.VISIBLE
    fun reversedVisible(v: View) = View.VISIBLE == v.visibility
    fun staticImport(v: View) = v.visibility == GONE
    fun zero(v: View) = v.visibility == 0
    fun applied(g: ViewGroup) = g.apply { childCount == 0 }
    fun thisChild(g: ViewGroup) = with(g) { this.childCount == 0 }
}

class Custom(context: Context) : View(context) {
    fun implicitProperty() = visibility == View.VISIBLE
    fun thisProperty() = this.visibility == View.GONE
}
