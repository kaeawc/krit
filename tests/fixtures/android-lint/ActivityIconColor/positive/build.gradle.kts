plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.ongoing"
    compileSdk = 36

    defaultConfig {
        applicationId = "com.example.ongoing"
        minSdk = 30
        targetSdk = 35
    }
}

dependencies {
    implementation("androidx.wear:wear-ongoing:1.0.0")
}
