plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.usektx"
    compileSdk = 36

    defaultConfig {
        applicationId = "com.example.usektx"
        minSdk = 24
        targetSdk = 35
    }
}

dependencies {
    implementation("androidx.core:core:1.16.0")
}
