plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.servers"
    compileSdk = 34

    defaultConfig {
        applicationId = "com.example.servers"
        minSdk = 24
        targetSdk = 34
    }

    flavorDimensions += "tier"
    productFlavors {
        create("free") { dimension = "tier" }
        create("paid") { dimension = "tier" }
    }
}
