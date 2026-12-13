package com.example.positive

import java.util.Date

// java.util.Date(int, int, int) is @java.lang.Deprecated in the JDK's
// class files, which the compiler reads as @kotlin.Deprecated:
// example.AnnotatedCall flags line 8.
fun legacyDate(): Date = Date(120, 0, 1)
