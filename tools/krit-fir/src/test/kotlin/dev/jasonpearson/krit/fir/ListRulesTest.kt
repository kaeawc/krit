package dev.jasonpearson.krit.fir

import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class ListRulesTest {
    @Test fun listsDiscoveredRuleIdsOnePerLine() {
        val ids = listRulesOutput().lines().filter { it.isNotEmpty() }
        assertEquals(FirRuleDiscovery.rules.map { it.ruleId }, ids)
        assertEquals(ids.sorted(), ids)
        // The Go registry owns the expected set: TestKnownFIRRulesMatchJar
        // compares this output with the rules whose registration sets FIRChecker.
        assertTrue(ids.isNotEmpty())
        assertEquals(ids.distinct(), ids)
        assertTrue(listRulesOutput().endsWith("\n"))
    }
}
