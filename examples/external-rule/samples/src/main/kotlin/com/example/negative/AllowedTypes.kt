package com.example.negative

// A class named Vector that is not java.util.Vector.
class Vector(val x: Int, val y: Int)

fun length(v: Vector): Int = v.x + v.y

fun copies(items: ArrayList<String>): List<String> = items.toList()
