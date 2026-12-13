package com.example.positive

import java.util.*

// java.util.Vector, named through a star import, a typealias and a type
// argument: example.BannedType flags lines 10, 12 and 14, and line 8,
// the alias's own expansion.
typealias LegacyList<T> = Vector<T>

fun starImported(items: Vector<String>): Int = items.size

fun throughAlias(items: LegacyList<Int>): Int = items.size

fun nested(items: Array<Vector<Int>>): Int = items.size
