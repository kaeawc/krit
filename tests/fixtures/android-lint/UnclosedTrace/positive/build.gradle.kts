plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.unclosedtrace"
    compileSdk = 36

    defaultConfig {
        applicationId = "com.example.unclosedtrace"
        minSdk = 21
        targetSdk = 35
    }
}

dependencies {
    implementation("androidx.tracing:tracing:1.2.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.8.1")
}
