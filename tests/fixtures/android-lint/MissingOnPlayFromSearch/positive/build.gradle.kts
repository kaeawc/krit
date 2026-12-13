plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.auto"
    compileSdk = 36

    defaultConfig {
        applicationId = "com.example.auto"
        minSdk = 24
        targetSdk = 35
    }
}

dependencies {
    implementation("androidx.media:media:1.7.0")
}
