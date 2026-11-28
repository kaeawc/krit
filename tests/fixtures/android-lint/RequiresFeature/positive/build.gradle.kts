plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.requiresfeature"
    compileSdk = 36

    defaultConfig {
        applicationId = "com.example.requiresfeature"
        minSdk = 24
        targetSdk = 35
    }
}

dependencies {
    implementation("androidx.annotation:annotation:1.9.1")
    implementation("androidx.webkit:webkit:1.18.0")
}
