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

rootProject.name = "krit-gradle-plugin"
