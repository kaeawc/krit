// RENDER_DIAGNOSTICS_FULL_TEXT
// go-lines: none
package test

// Classifiers inside companion objects are indexed as lookalikes (#1944), so Go agrees with FIR.
class Screen {
    companion object {
        class Context { fun getSystemService(name: String): Any = Any() }
        fun service(context: Context): String = context.getSystemService("service") as String
    }
}
