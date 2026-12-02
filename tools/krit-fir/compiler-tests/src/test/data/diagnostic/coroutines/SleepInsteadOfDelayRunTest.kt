// RENDER_DIAGNOSTICS_FULL_TEXT
// go-lines: 22
// delay() in the runTest body, or in a function with a TestScope receiver, runs on the test
// scheduler's virtual clock, so a Thread.sleep there is a deliberate wall-clock wait and is not
// reported. A real dispatcher inside the body still is.
package test

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withContext

fun body() = runTest {
    Thread.sleep(10)
}

suspend fun TestScope.helper() {
    Thread.sleep(10)
}

fun realDispatcher() = runTest {
    withContext(Dispatchers.IO) { Thread.<!SleepInsteadOfDelay!>sleep<!>(10) }
}
