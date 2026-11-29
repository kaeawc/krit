package com.example

import androidx.lifecycle.MutableLiveData
import com.example.util.requireNotNull
import com.example.util.run

class ImportedProofs {
    private val live = MutableLiveData<String>()

    // Project requireNotNull and run, which neither throw nor run the lambda: Lint reports only the first.
    fun importedRequire(x: String?) {
        requireNotNull(x)
        live.value = x
    }

    fun importedRun(x: String?) {
        x ?: run { throw IllegalStateException() }
        live.value = x
    }
}
