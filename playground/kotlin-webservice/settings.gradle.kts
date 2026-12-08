pluginManagement {
    repositories {
        maven {
            name = "GoogleMavenCentralMirror"
            url = uri("https://maven-central.storage-download.googleapis.com/maven2/")
        }
        // Fallback for artifacts the mirror has not synced yet.
        mavenCentral()
        gradlePluginPortal()
    }
    includeBuild("../../krit-gradle-plugin")
    includeBuild("../../krit-custom-rule-plugin")
    includeBuild("../../krit-settings-plugin")
}

plugins {
    id("dev.jasonpearson.krit.settings")
}

dependencyResolutionManagement {
    repositories {
        maven {
            name = "GoogleMavenCentralMirror"
            url = uri("https://maven-central.storage-download.googleapis.com/maven2/")
        }
        // Fallback for artifacts the mirror has not synced yet.
        mavenCentral()
    }
}

// Composite-build substitution for the Kotlin custom-rule SPI used by
// :custom-rules. With this in place the `dev.jasonpearson.krit:krit-rule-api`
// dependency resolves to the local source build instead of requiring a
// published artifact.
includeBuild("../../tools/krit-rule-api")

rootProject.name = "kotlin-webservice"

include(":custom-rules")
project(":custom-rules").projectDir = file("../custom-rules")

krit {
    ignoreFailures = true
    // :custom-rules is a rule producer, not a target for analysis.
    skip(":custom-rules")
}
