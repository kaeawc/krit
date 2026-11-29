package dev.jasonpearson.krit.fir.runner

import java.io.File
import kotlin.test.assertTrue
import org.junit.jupiter.api.Test

/** The build hands every test JVM the jars TestJars names, so no AnalysisSession test can skip for want of one (#2057). */
class TestJarsTest {
    @Test
    fun buildHandsTheTestJvmEachJar() {
        for ((jar, prefix) in listOf(
            TestJars.kotlinStdlib to "kotlin-stdlib-2",
            TestJars.kotlinTest to "kotlin-test-2",
            TestJars.junit4 to "junit-4.13.2",
        )) {
            val name = File(jar).name
            assertTrue(name.startsWith(prefix) && name.endsWith(".jar"), "$jar is not a $prefix jar")
        }
    }
}
