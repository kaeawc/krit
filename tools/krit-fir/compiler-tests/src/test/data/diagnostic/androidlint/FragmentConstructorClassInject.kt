// RENDER_DIAGNOSTICS_FULL_TEXT
// go-lines: 25
// Metro-style DI puts @Inject / @AssistedInject on the class instead of its
// primary constructor. The DI graph builds the class, so, as for a
// constructor annotation, neither Go nor FIR reports it.
package test

import androidx.fragment.app.Fragment

@Target(AnnotationTarget.CLASS, AnnotationTarget.CONSTRUCTOR)
annotation class Inject

@Target(AnnotationTarget.CLASS, AnnotationTarget.CONSTRUCTOR)
annotation class AssistedInject

class Repo

@Inject
class ClassInjected(private val repo: Repo) : Fragment()

@AssistedInject
class ClassAssisted(private val repo: Repo) : Fragment()

// Control: no injection annotation.
<!FragmentConstructor!>class<!> Plain(private val repo: Repo) : Fragment()
