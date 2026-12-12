package dev.krit.firsample.app

import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import org.junit.Assert.assertFalse
import org.junit.Test
import org.junit.runner.RunWith
import com.google.android.material.R as MaterialR

// An instrumented test that uses an Android library's R
// (com.google.android.material.R). On AGP 9 that class comes from the AAR's
// transformed api jar, not from the module's R jar, so it stays FIR-checked
// when the fir-coverage workflow deletes every R jar (#2131). krit's R.txt
// stubs (for AGP's jars/classes.jar layout) are not exercised here.
@RunWith(AndroidJUnit4::class)
class MaterialStringsInstrumentedTest {
    @Test
    fun readsMaterialString() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        assertFalse(context.getString(MaterialR.string.mtrl_picker_save).isEmpty())
    }
}
