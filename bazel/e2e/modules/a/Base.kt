package modules.a

// Called from //modules/b.
fun baseApi(x: Int): Int = x + 1

// Called only from //modules/a:top, another target in this package.
fun siblingOnly(x: Int): Int = x * 2

// Called only from BaseUse.kt in this target: could be internal.
fun ownOnly(x: Int): Int = x - 1

// Called only from Extra.kt, which no target lists: the call still counts.
fun extraOnly(x: Int): Int = x + 3
