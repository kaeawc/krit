plugins {
    kotlin("jvm") version "2.3.21"
    application
    // No `id("dev.jasonpearson.krit")` — auto-applied by the
    // dev.jasonpearson.krit.settings plugin from settings.gradle.kts.
}

group = "com.example"
version = "1.0.0"

application {
    mainClass.set("com.example.ApplicationKt")
}

repositories {
    maven {
        name = "GoogleMavenCentralMirror"
        url = uri("https://maven-central.storage-download.googleapis.com/maven2/")
    }
    // Fallback for artifacts the mirror has not synced yet.
    mavenCentral()
}

dependencies {
    implementation("io.ktor:ktor-server-core:3.4.3")
    implementation("io.ktor:ktor-server-netty:3.4.3")
    implementation("io.ktor:ktor-server-content-negotiation:3.4.3")
    implementation("io.ktor:ktor-serialization-kotlinx-json:3.4.3")

    // `dev.jasonpearson.krit.custom` publishes a `krit-rule-bundle` variant
    // here; the host plugin's `kritCustomRules` configuration resolves it.
    kritCustomRules(project(":custom-rules"))
}

// `krit.yml` next to this file is auto-discovered by the CLI's walk-up
// config search, so no `config = file(...)` line is needed. `ignoreFailures`
// flows in from the root settings.
krit {
    fir = false // This dev example does not stage a krit-fir jar.
    reports {
        plain.required = true
        json.required = true
    }

    advanced {
        // Use the krit binary built from this checkout (`make build` or
        // `go build -o krit ./cmd/krit/` at the repo root) so the demo does
        // not depend on a published release. Drop this block to fall back to
        // the version downloaded from GitHub Releases.
        val localKrit = rootDir.resolve("../../krit")
        if (localKrit.isFile) {
            binary = localKrit
        }
    }
}
