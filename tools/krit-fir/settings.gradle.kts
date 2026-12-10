pluginManagement {
    repositories {
        maven {
            name = "GoogleMavenCentralMirror"
            url = uri("https://maven-central.storage-download.googleapis.com/maven2/")
        }
        // Fallback for plugins the mirror does not have.
        gradlePluginPortal()
    }
}

rootProject.name = "krit-fir"
include("compiler-tests")

include(":krit-rule-api")
project(":krit-rule-api").projectDir = file("../krit-rule-api")

dependencyResolutionManagement {
    repositories {
        maven {
            name = "GoogleMavenCentralMirror"
            url = uri("https://maven-central.storage-download.googleapis.com/maven2/")
        }
        // Fallback for artifacts the mirror has not synced yet.
        mavenCentral()
        exclusiveContent {
            forRepository {
                maven("https://redirector.kotlinlang.org/maven/intellij-dependencies")
            }
            filter {
                includeModule("org.jetbrains.kotlin", "kotlin-compiler")
                includeModule("org.jetbrains.kotlin", "kotlin-script-runtime")
                includeModule("org.jetbrains.kotlin", "kotlin-stdlib-jdk7")
                includeModule("org.jetbrains.kotlin", "kotlin-stdlib-jdk8")
                includeModuleByRegex("org.jetbrains.kotlin", ".*-for-ide")
            }
        }
    }
}
