plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.requireswindowsdk"
    compileSdk = 36

    defaultConfig {
        applicationId = "com.example.requireswindowsdk"
        minSdk = 24
        targetSdk = 35
    }
}

dependencies {
    implementation("androidx.annotation:annotation:1.9.1")
    implementation("androidx.window:window:1.5.1")
}
