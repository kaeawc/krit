// RENDER_DIAGNOSTICS_FULL_TEXT
// go-lines: none
package test

// Classifiers inside enum class bodies are indexed as lookalikes (#1944), so Go agrees with FIR.
enum class E {
    A;
    class Context { fun getSystemService(name: String): Any = Any() }
    fun service(context: Context): String = context.getSystemService("service") as String
}
