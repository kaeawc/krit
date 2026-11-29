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
    implementation("androidx.core:core-ktx:1.16.0")
    implementation("androidx.navigation:navigation-runtime-ktx:2.7.7")
    implementation("androidx.collection:collection-ktx:1.4.5")
}
