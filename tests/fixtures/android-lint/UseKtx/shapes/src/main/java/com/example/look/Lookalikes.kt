package com.example.look

object Color {
    fun parseColor(s: String): Int = s.length
}

object Uri {
    fun parse(s: String): String = s
}

class Menu {
    fun size(): Int = 0
    fun getItem(i: Int): String = "$i"
}

open class View {
    var visibility: Int = 0
    val childCount: Int = 0

    companion object {
        const val VISIBLE = 0
    }
}

class Lookalikes {
    fun color() = Color.parseColor("#000000")
    fun uri() = Uri.parse("https://example.com")
    fun menuEmpty(menu: Menu) = menu.size() == 0
    fun menuItem(menu: Menu) = menu.getItem(0)
    fun visible(v: View) = v.visibility == View.VISIBLE
    fun children(v: View) = v.childCount == 0
}

class LocalNames : android.view.View(null) {
    fun shadowed(): Boolean {
        val visibility = 4
        return visibility == android.view.View.VISIBLE
    }

    fun text() = "Uri.parse(\"x\") and menu.size() == 0"
    // Uri.parse("commented")
}
