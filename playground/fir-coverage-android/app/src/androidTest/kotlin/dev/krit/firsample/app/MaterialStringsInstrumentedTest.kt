package dev.krit.firsample.app

import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import org.junit.Assert.assertFalse
import org.junit.Test
import org.junit.runner.RunWith
import com.google.android.material.R as MaterialR

// An instrumented test that uses an Android library's R
// (com.google.android.material.R). FIR compiles it against that AAR's R class;
// on an unbuilt checkout, with no R jars, krit synthesizes the class from the
// AAR's R.txt, so this file stays FIR-checked (#2131).
@RunWith(AndroidJUnit4::class)
class MaterialStringsInstrumentedTest {
    @Test
    fun readsMaterialString() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        assertFalse(context.getString(MaterialR.string.mtrl_picker_save).isEmpty())
    }
}
