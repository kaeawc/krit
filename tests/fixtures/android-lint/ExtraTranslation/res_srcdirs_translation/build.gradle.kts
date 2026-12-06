plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.invoices"
    compileSdk = 34
    sourceSets {
        getByName("main") {
            res.srcDirs("res-extra")
        }
    }
    defaultConfig {
        minSdk = 24
    }
}
