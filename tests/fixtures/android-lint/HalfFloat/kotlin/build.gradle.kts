plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.halffloat"
    compileSdk = 36

    defaultConfig {
        applicationId = "com.example.halffloat"
        minSdk = 26
        targetSdk = 35
    }
}

dependencies {
    implementation("androidx.annotation:annotation:1.9.1")
}
