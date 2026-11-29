package com.example

import android.app.Activity
import android.content.Intent
import android.content.res.Resources
import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.ColorSpace
import android.graphics.drawable.BitmapDrawable
import android.graphics.drawable.ColorDrawable
import android.net.Uri
import android.text.Spanned
import android.text.TextUtils
import android.util.LongSparseArray
import android.util.Range
import android.util.SparseArray
import android.util.SparseBooleanArray
import android.util.SparseIntArray
import android.util.SparseLongArray
import android.view.Menu
import android.view.View
import android.view.ViewGroup
import androidx.core.text.HtmlCompat
import androidx.navigation.Navigation
import java.util.Locale

class Calls {
    fun uriLiteral() = Uri.parse("https://example.com")
    fun uriParam(s: String) = Uri.parse(s)
    fun uriNullable(n: String?) = Uri.parse(n)
    fun uriPlatform(intent: Intent) = Uri.parse(intent.getStringExtra("x"))
    fun uriBang(n: String?) = Uri.parse(n!!)
    fun uriElvis(n: String?) = Uri.parse(n ?: "")
    fun uriSmartCast(n: String?): Uri? {
        if (n != null) {
            return Uri.parse(n)
        }
        return null
    }
    fun uriLocal(): Uri {
        val s = "https://example.com"
        return Uri.parse(s)
    }
    fun uriTemplate(host: String) = Uri.parse("https://$host")
    fun uriToString(o: Any) = Uri.parse(o.toString())
    fun uriQualified(s: String) = android.net.Uri.parse(s)
    fun uriChained(s: String) = Uri.parse(s).buildUpon()
    fun uriNested(s: String) = listOf(Uri.parse(s))

    fun trimmed(cs: CharSequence) = TextUtils.getTrimmedLength(cs)
    fun digits(s: String) = TextUtils.isDigitsOnly(s)
    fun encode(s: String) = TextUtils.htmlEncode(s)
    fun direction(locale: Locale) = TextUtils.getLayoutDirectionFromLocale(locale)

    fun html2(s: String) = HtmlCompat.fromHtml(s, HtmlCompat.FROM_HTML_MODE_LEGACY)
    fun html4(s: String) = HtmlCompat.fromHtml(s, HtmlCompat.FROM_HTML_MODE_LEGACY, null, null)
    fun html4Compact(s: String) = HtmlCompat.fromHtml(s, HtmlCompat.FROM_HTML_MODE_COMPACT, null, null)
    fun toHtml(spanned: Spanned) = HtmlCompat.toHtml(spanned, HtmlCompat.TO_HTML_PARAGRAPH_LINES_CONSECUTIVE)

    fun bitmap3() = Bitmap.createBitmap(10, 10, Bitmap.Config.ARGB_8888)
    fun bitmap3Rgb(w: Int, h: Int) = Bitmap.createBitmap(w, h, Bitmap.Config.RGB_565)
    fun bitmap5(w: Int, h: Int, cs: ColorSpace) = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888, true, cs)
    fun bitmapCrop(bmp: Bitmap, w: Int, h: Int) = Bitmap.createBitmap(bmp, 0, 0, w, h)
    fun bitmap4(w: Int, h: Int) = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888, true)
    fun scaled(bmp: Bitmap, w: Int, h: Int) = Bitmap.createScaledBitmap(bmp, w, h, true)
    fun scaledNoFilter(bmp: Bitmap, w: Int, h: Int) = Bitmap.createScaledBitmap(bmp, w, h, false)
    fun drawable(res: Resources, bmp: Bitmap) = BitmapDrawable(res, bmp)
    fun drawablePath(res: Resources) = BitmapDrawable(res, "path")
    fun colorDrawable() = ColorDrawable(Color.RED)
    fun colorDrawableParam(color: Int) = ColorDrawable(color)

    fun redInt(c: Int) = Color.red(c)
    fun redLong(c: Long) = Color.red(c)
    fun greenLong(c: Long) = Color.green(c)
    fun blueLong(c: Long) = Color.blue(c)
    fun alphaLong(c: Long) = Color.alpha(c)
    fun redLiteral() = Color.red(0xFF00FF00L)
    fun parse() = Color.parseColor("#ffffff")
    fun argb(c: Long) = Color.toArgb(c)

    fun nav(activity: Activity) = Navigation.findNavController(activity, 1)
    fun navView(view: View) = Navigation.findNavController(view)

    fun menuEmpty(menu: Menu) = menu.size() == 0
    fun menuNotEmpty(menu: Menu) = menu.size() != 0
    fun menuPositive(menu: Menu) = menu.size() > 0
    fun menuSize(menu: Menu) = menu.size()
    fun menuReversed(menu: Menu) = 0 == menu.size()
    fun menuParens(menu: Menu) = (menu.size()) == 0
    fun menuAnd(menu: Menu, a: Boolean) = a && menu.size() == 0
    fun menuItem(menu: Menu) = menu.getItem(0)

    fun sparse(a: SparseArray<String>) = a.size() == 0
    fun sparseInt(a: SparseIntArray) = a.size() != 0
    fun sparseBool(a: SparseBooleanArray) = a.size()
    fun sparseLong(a: SparseLongArray) = a.size() == 0
    fun longSparse(a: LongSparseArray<String>) = a.size() == 0
    fun xLongSparse(a: androidx.collection.LongSparseArray<String>) = a.size()
    fun sparseValue(a: SparseArray<String>, v: String) = a.indexOfValue(v) >= 0
    fun sparseIntValue(a: SparseIntArray) = a.indexOfValue(3) != -1

    fun childEmpty(g: ViewGroup) = g.childCount == 0
    fun childCall(g: ViewGroup) = g.getChildCount() == 0
    fun childSize(g: ViewGroup) = g.childCount
    fun childNotEmpty(g: ViewGroup) = g.childCount > 0
    fun contains(g: ViewGroup, v: View) = g.indexOfChild(v) != -1
    fun containsGe(g: ViewGroup, v: View) = g.indexOfChild(v) >= 0

    fun visible(v: View) = v.visibility == View.VISIBLE
    fun visibleCall(v: View) = v.getVisibility() == View.VISIBLE
    fun gone(v: View) = v.getVisibility() == View.GONE
    fun invisible(v: View) = v.getVisibility() == View.INVISIBLE

    fun intersect(a: Range<Int>, b: Range<Int>) = a.intersect(b)
    fun intersect2(a: Range<Int>) = a.intersect(1, 2)
    fun pixel(bmp: Bitmap) = bmp.getPixel(1, 2)
    fun setPixel(bmp: Bitmap) = bmp.setPixel(1, 2, 3)
    fun pixelNullable(bmp: Bitmap?) = bmp?.getPixel(1, 2)
}

class Box(context: android.content.Context) : ViewGroup(context) {
    override fun onLayout(changed: Boolean, l: Int, t: Int, r: Int, b: Int) {}
    fun implicitEmpty() = childCount == 0
    fun implicitCall() = getChildCount() == 0
    fun implicitVisible() = getVisibility() == View.VISIBLE
}
