import org.gradle.api.publish.maven.tasks.PublishToMavenRepository

plugins {
    kotlin("jvm") version "2.4.21"
    id("com.gradleup.shadow") version "9.6.1"
    `maven-publish`
    signing
}

group = "dev.jasonpearson.krit"
version = (findProperty("kritVersion") as String?)
    ?.takeIf { it.isNotBlank() }
    ?: System.getenv("KRIT_VERSION")?.takeIf { it.isNotBlank() }
    ?: "0.0.0-SNAPSHOT"

val isSnapshot = version.toString().endsWith("-SNAPSHOT")

val kotlinVersion = "2.4.21"
extra["kotlinVersion"] = kotlinVersion

val bundledKotlinStdlib by configurations.creating {
    isCanBeConsumed = false
    isCanBeResolved = true
}

// A real compiler plugin and its runtime for the compiler-plugin tests (CompilerPluginsTest): the embeddable build,
// which is what a project's Gradle model exports (KGP compiles with the embeddable compiler).
val testCompilerPlugin by configurations.creating {
    isCanBeConsumed = false
    isCanBeResolved = true
}
val testCompilerPluginRuntime by configurations.creating {
    isCanBeConsumed = false
    isCanBeResolved = true
}
// The embeddable Compose compiler plugin, which refers to relocated IntelliJ classes and cannot load into the plain
// compiler krit-fir embeds: the probe must drop it alone and keep the plugins next to it (#1598).
val testComposePlugin by configurations.creating {
    isCanBeConsumed = false
    isCanBeResolved = true
}
// Its plain twin, which the Gradle model exports next to it and which loads into the plain compiler (#1725).
val testComposePluginPlain by configurations.creating {
    isCanBeConsumed = false
    isCanBeResolved = true
}

// The jars the AnalysisSession tests compile their sources against, handed to the test JVM by path
// (krit.fir.test.kotlinStdlib, .kotlinTest, .junit4; read by TestJars) so the tests never walk a Gradle cache: with
// GRADLE_USER_HOME elsewhere that walk found nothing, and six classes skipped every test and still passed (#2057).
val testAnalysisKotlinStdlib by configurations.creating {
    isCanBeConsumed = false
    isCanBeResolved = true
}
val testAnalysisKotlinTest by configurations.creating {
    isCanBeConsumed = false
    isCanBeResolved = true
}
val testAnalysisJunit4 by configurations.creating {
    isCanBeConsumed = false
    isCanBeResolved = true
}

val bundledStdlibResources = layout.buildDirectory.dir("generated/kotlin-stdlib-resources")
val copyKotlinStdlib by tasks.registering(Copy::class) {
    from(bundledKotlinStdlib)
    into(bundledStdlibResources.map { it.dir("krit") })
    rename { "kotlin-stdlib.jar" }
}

sourceSets.main {
    resources.srcDir(bundledStdlibResources)
}
tasks.processResources {
    dependsOn(copyKotlinStdlib)
}

kotlin {
    jvmToolchain(21)
    compilerOptions {
        freeCompilerArgs.add("-Xcontext-parameters")
    }
}

dependencies {
    add(bundledKotlinStdlib.name, "org.jetbrains.kotlin:kotlin-stdlib:$kotlinVersion") { isTransitive = false }
    // Kotlin compiler bundled into the fat JAR — provides FIR checker API, K2JVMCompiler, and plugin infra
    implementation("org.jetbrains.kotlin:kotlin-compiler:$kotlinVersion")
    // krit-rule-api: KritRule + KritRuleInfo + Capability + RuleApiVersion.
    // The plugin loader inspects ServiceLoader-discovered impls of these
    // types against the daemon's compatible SDK version.
    implementation(project(":krit-rule-api"))

    add(testCompilerPlugin.name, "org.jetbrains.kotlin:kotlin-serialization-compiler-plugin-embeddable:$kotlinVersion") { isTransitive = false }
    add(testCompilerPluginRuntime.name, "org.jetbrains.kotlinx:kotlinx-serialization-core-jvm:1.11.0") { isTransitive = false }
    add(testComposePlugin.name, "org.jetbrains.kotlin:kotlin-compose-compiler-plugin-embeddable:$kotlinVersion") { isTransitive = false }
    add(testComposePluginPlain.name, "org.jetbrains.kotlin:kotlin-compose-compiler-plugin:$kotlinVersion") { isTransitive = false }
    add(testAnalysisKotlinStdlib.name, "org.jetbrains.kotlin:kotlin-stdlib:$kotlinVersion") { isTransitive = false }
    add(testAnalysisKotlinTest.name, "org.jetbrains.kotlin:kotlin-test:$kotlinVersion") { isTransitive = false }
    add(testAnalysisJunit4.name, "junit:junit:4.13.2") { isTransitive = false }

    testImplementation("org.junit.jupiter:junit-jupiter:6.1.3")
    testImplementation(kotlin("test"))
    testRuntimeOnly("org.junit.platform:junit-platform-launcher")
}

tasks.shadowJar {
    archiveClassifier.set("")
    // Keep the launcher path stable while project version drives publication coordinates.
    archiveFileName.set("krit-fir.jar")
    // Include Krit's license and the shared Apache-2.0 notices for bundled dependencies.
    from(layout.projectDirectory.file("../../LICENSE")) {
        into("META-INF")
        rename { "LICENSE-krit.txt" }
    }
    from(layout.projectDirectory.file("../THIRD_PARTY_NOTICES.txt")) {
        into("META-INF")
    }
    mergeServiceFiles()
    // The oracle only runs the JVM frontend and backend. Drop the JS, Wasm and Native code generators and
    // the native libraries of platforms the krit CLI is not released for (it falls back to pure Java).
    exclude(
        "org/jetbrains/kotlin/ir/backend/js/**",
        "org/jetbrains/kotlin/js/parser/**",
        "org/jetbrains/kotlin/js/backend/**",
        "org/jetbrains/kotlin/js/inline/**",
        "org/jetbrains/kotlin/js/translate/**",
        "org/jetbrains/kotlin/backend/wasm/**",
        "org/jetbrains/kotlin/wasm/ir/**",
        "org/jetbrains/kotlin/backend/konan/**",
        "org/jetbrains/kotlin/buildtools/api/js/**",
        "org/jetbrains/kotlin/buildtools/api/wasm/**",
        "org/jetbrains/kotlin/fir/analysis/js/**",
        "org/jetbrains/kotlin/fir/analysis/native/**",
        "org/jetbrains/kotlin/fir/analysis/wasm/**",
        "org/jetbrains/kotlin/fir/analysis/web/**",
        "org/jetbrains/kotlin/cli/pipeline/web/**",
        // Nothing outside this package references the JNA platform helpers (Win32/COM/X11 bindings).
        "com/sun/jna/platform/**",
        "com/sun/jna/sunos-*/**",
        "com/sun/jna/freebsd-*/**",
        "com/sun/jna/openbsd-*/**",
        "com/sun/jna/aix-*/**",
        "com/sun/jna/android-*/**",
        "com/sun/jna/linux-ppc*/**",
        "com/sun/jna/linux-mips*/**",
        "com/sun/jna/linux-s390x/**",
        "com/sun/jna/linux-riscv64/**",
        "com/sun/jna/linux-arm/**",
        "com/sun/jna/linux-armel/**",
        "com/sun/jna/linux-x86/**",
        "com/sun/jna/win32-x86/**",
        "net/jpountz/util/linux/ppc64le/**",
        "net/jpountz/util/linux/s390x/**",
        "net/jpountz/util/linux/i386/**",
        // JLine and Jansi terminal natives for platforms the krit CLI is not released for (it ships
        // linux/darwin amd64+arm64 and windows amd64); the libraries fall back to a dumb terminal.
        "com/sun/jna/win32-aarch64/**",
        "org/jline/nativ/FreeBSD/**",
        "org/jline/nativ/Windows/arm64/**",
        "org/jline/nativ/Windows/x86/**",
        "org/jline/nativ/Linux/arm/**",
        "org/jline/nativ/Linux/armv6/**",
        "org/jline/nativ/Linux/armv7/**",
        "org/jline/nativ/Linux/ppc64/**",
        "org/jline/nativ/Linux/x86/**",
        "org/jline/nativ/Mac/x86/**",
        "org/fusesource/jansi/internal/native/FreeBSD/**",
        "org/fusesource/jansi/internal/native/Windows/x86/**",
        "org/fusesource/jansi/internal/native/Linux/arm/**",
        "org/fusesource/jansi/internal/native/Linux/armv6/**",
        "org/fusesource/jansi/internal/native/Linux/armv7/**",
        "org/fusesource/jansi/internal/native/Linux/ppc64/**",
        "org/fusesource/jansi/internal/native/Linux/x86/**",
        "org/fusesource/jansi/internal/native/Mac/x86/**",
        // Kotlin K1 (PSI-to-IR, CFG), build-tools, javac, REPL and klib ABI code that the K2 JVM pipeline never
        // reaches (no static reference from the launcher, service files or other bundled classes).
        "org/jetbrains/kotlin/psi2ir/**",
        "org/jetbrains/kotlin/buildtools/**",
        "org/jetbrains/kotlin/build/**",
        "org/jetbrains/kotlin/javac/**",
        "org/jetbrains/kotlin/library/abi/**",
        "org/jetbrains/kotlin/incremental/classpathDiff/**",
        "org/jetbrains/kotlin/cli/common/repl/**",
        "org/jetbrains/kotlin/cfg/pseudocode/**",
        "org/jetbrains/kotlin/checkers/**",
        "org/jetbrains/kotlin/descriptors/runtime/**",
        "it/unimi/dsi/fastutil/shorts/**",
        "it/unimi/dsi/fastutil/chars/**",
        "it/unimi/dsi/fastutil/floats/**",
        "it/unimi/dsi/fastutil/booleans/**",
        // klib IR serialization and implementation and native binary options and diagnostics: the JVM
        // pipeline never reaches them (no static reference from the launcher, service files, or other bundled
        // classes). IR lowerings stay because bundled compiler plugins (Compose etc.) call into them. The IR
        // manglers in serialization/mangle stay too: the JVM backend that builds the incremental snapshot calls
        // them, and without them every snapshot build failed (#1599). TestFirIncrementalSnapshotThroughShadowJar
        // runs that backend through this jar.
        "org/jetbrains/kotlin/backend/common/serialization/*.class",
        "org/jetbrains/kotlin/backend/common/serialization/encodings/**",
        "org/jetbrains/kotlin/backend/common/serialization/metadata/**",
        "org/jetbrains/kotlin/backend/common/serialization/proto/**",
        "org/jetbrains/kotlin/backend/common/serialization/signature/**",
        "org/jetbrains/kotlin/library/impl/**",
        "org/jetbrains/kotlin/config/nativeBinaryOptions/**",
        "org/jetbrains/kotlin/resolve/konan/diagnostics/**",
        // Packages with no static or string reference from the launcher, service and extension files, or any other
        // bundled class: jline and antlr, telemetry, incremental-compilation storage, K1 control-flow, synthetic and
        // REPL helpers, JS/native tooling and the IntelliJ persistent-storage internals. Compiler-plugin-facing API
        // packages (IR lowerings, ir.inline, fir.plugin, asJava) are not listed.
        "org/jline/**",
        "org/antlr/**",
        "io/opentelemetry/**",
        "org/jetbrains/kotlin/incremental/storage/**",
        "org/jetbrains/kotlin/incremental/snapshots/**",
        "org/jetbrains/kotlin/incremental/dirtyFiles/**",
        "org/jetbrains/kotlin/incremental/javaInterop/**",
        "org/jetbrains/kotlin/incremental/impl/**",
        "org/jetbrains/kotlin/incremental/util/**",
        "org/jetbrains/kotlin/incremental/multiproject/**",
        "org/jetbrains/kotlin/konan/library/**",
        "org/jetbrains/kotlin/konan/config/**",
        "org/jetbrains/kotlin/konan/properties/**",
        "org/jetbrains/kotlin/konan/exec/**",
        "org/jetbrains/kotlin/cli/js/**",
        "org/jetbrains/kotlin/js/sourceMap/**",
        "org/jetbrains/kotlin/js/artifacts/**",
        "org/jetbrains/kotlin/js/util/**",
        "org/jetbrains/kotlin/js/common/**",
        "org/jetbrains/kotlin/ir/objcinterop/**",
        "org/jetbrains/kotlin/library/metadata/resolver/impl/**",
        "org/jetbrains/kotlin/cfg/variable/**",
        "org/jetbrains/kotlin/cfg/pseudocodeTraverser/**",
        "org/jetbrains/kotlin/synthetic/**",
        "org/jetbrains/kotlin/analyzer/common/**",
        "org/jetbrains/kotlin/resolve/repl/**",
        "org/jetbrains/kotlin/utils/graalvm/**",
        "org/jetbrains/kotlin/utils/kapt/**",
        "com/intellij/util/io/pagecache/**",
        "com/intellij/util/io/keyStorage/**",
        "com/intellij/util/io/stats/**",
        "com/intellij/util/io/storage/**",
        "com/google/common/graph/**",
        "com/google/common/hash/**",
    )
    manifest {
        attributes(
            "Main-Class" to "dev.jasonpearson.krit.fir.MainKt",
            "Multi-Release" to "true",
        )
    }
    minimize {
        exclude(dependency("org.jetbrains.kotlin:kotlin-compiler:.*"))
        // kotlin-stdlib carries runtime support classes (e.g.
        // `NoWhenBranchMatchedException`) that Kotlin codegen emits
        // references to without the minimizer seeing a direct call
        // site. Excluding stdlib from minimization keeps those
        // classes in the shadow jar so the launcher can initialize.
        exclude(dependency("org.jetbrains.kotlin:kotlin-stdlib:.*"))
    }
}

// Test JVMs per test task (-Pkrit.fir.test.forks=N; default: half the logical CPUs, about one per core). The suites
// are CPU-bound compiles and fork-safe: each compile uses its own temp dirs, and the shared krit.fir.cache.dir is
// built for concurrent processes (per-process, locked snapshot roots). Each fork JIT-compiles the Kotlin compiler
// anew, so forks beyond the physical cores (a CI runner's 4 vCPUs are 2 cores) cost more than they gain. Gradle also
// bounds all forks together by --max-workers. Classes are dealt to forks round-robin: a class is the unit of
// parallelism.
val testForks = (findProperty("krit.fir.test.forks") as String?)?.toInt()
    ?: (Runtime.getRuntime().availableProcessors() / 2).coerceAtLeast(1)
extra["testForks"] = testForks
tasks.withType<Test>().configureEach {
    maxParallelForks = testForks
}

val differentialTag = "incremental-differential"
val plannerTag = "incremental-planner"
val benchTag = "incremental-bench"

tasks.test {
    useJUnitPlatform {
        // The split differential compiles thousands of module slices; it runs in
        // its own task (incrementalDifferentialTest) and CI step.
        excludeTags(differentialTag, plannerTag, benchTag)
    }
    // AnalysisSessionAnalyzeTest drives the embedded K2 compiler and
    // needs the krit-fir plugin classes on the plugin classpath. Point
    // it at the plain `:jar` output (the compiler runtime is already
    // on the test classpath via the `kotlin-compiler` dep), so tests
    // don't need to wait for the slower shadow-jar build.
    dependsOn("jar")
    val pluginJar = tasks.named("jar", Jar::class.java).flatMap { it.archiveFile }
    inputs.file(pluginJar)
    systemProperty(
        "krit.fir.plugin.jar",
        pluginJar.get().asFile.absolutePath,
    )
    // Sessions that snapshot a module write under krit's cache dir: keep tests out of the user's.
    systemProperty("krit.fir.cache.dir", layout.buildDirectory.dir("test-krit-cache").get().asFile.absolutePath)
    // Fingerprint the jars by content, not by their paths under GRADLE_USER_HOME,
    // so a cached test result is reused from another home or machine.
    inputs.files(testCompilerPlugin, testCompilerPluginRuntime, testComposePlugin, testComposePluginPlain)
        .withPropertyName("testCompilerPlugins")
        .withNormalizer(ClasspathNormalizer::class)
    inputs.files(testAnalysisKotlinStdlib, testAnalysisKotlinTest, testAnalysisJunit4)
        .withPropertyName("testAnalysisJars")
        .withNormalizer(ClasspathNormalizer::class)
    val pluginJars = files(testCompilerPlugin)
    val pluginRuntime = files(testCompilerPluginRuntime)
    val composeJar = files(testComposePlugin)
    val composePlainJar = files(testComposePluginPlain)
    val analysisStdlib = files(testAnalysisKotlinStdlib)
    val analysisKotlinTest = files(testAnalysisKotlinTest)
    val analysisJunit4 = files(testAnalysisJunit4)
    jvmArgumentProviders += CommandLineArgumentProvider {
        listOf(
            "-Dkrit.fir.test.serializationPlugin=" + pluginJars.singleFile.absolutePath,
            "-Dkrit.fir.test.serializationRuntime=" + pluginRuntime.singleFile.absolutePath,
            "-Dkrit.fir.test.composePlugin=" + composeJar.singleFile.absolutePath,
            "-Dkrit.fir.test.composePluginPlain=" + composePlainJar.singleFile.absolutePath,
            "-Dkrit.fir.test.kotlinStdlib=" + analysisStdlib.singleFile.absolutePath,
            "-Dkrit.fir.test.kotlinTest=" + analysisKotlinTest.singleFile.absolutePath,
            "-Dkrit.fir.test.junit4=" + analysisJunit4.singleFile.absolutePath,
        )
    }
}

// FirIncrementalSplitDifferentialTest: a full-vs-slice compile of the compiler-test
// data, asserting that only tiered rules (FirRule.wholeCompilationReason) differ.
// Tuning: -Pkrit.fir.differential.sample=N (every Nth scenario), -Pkrit.fir.differential.only=Name.
tasks.register<Test>("incrementalDifferentialTest") {
    description = "Split differential: only whole-compilation-tiered rules may differ on a slice compile."
    group = "verification"
    useJUnitPlatform { includeTags(differentialTag) }
    testClassesDirs = sourceSets.test.get().output.classesDirs
    classpath = sourceSets.test.get().runtimeClasspath
    // CI runs the two variants in separate jobs: -Pkrit.fir.differential.leftOut=only runs just the left-out-file
    // variant, =skip everything else. Unset runs both.
    val leftOutVariant = "dev.jasonpearson.krit.fir.incremental.FirIncrementalSplitDifferentialLeftOutTest"
    when (val leftOut = findProperty("krit.fir.differential.leftOut") as String?) {
        null, "" -> {}
        "only" -> filter.includeTestsMatching(leftOutVariant)
        "skip" -> filter.excludeTestsMatching(leftOutVariant)
        else -> throw GradleException("krit.fir.differential.leftOut must be 'only' or 'skip', not '$leftOut'")
    }
    dependsOn("jar")
    val pluginJar = tasks.named("jar", Jar::class.java).flatMap { it.archiveFile }
    inputs.file(pluginJar)
    inputs.dir(project.file("compiler-tests/src/test/data")).withPropertyName("testData")
    systemProperty("krit.fir.plugin.jar", pluginJar.get().asFile.absolutePath)
    systemProperty("krit.fir.cache.dir", layout.buildDirectory.dir("test-krit-cache").get().asFile.absolutePath)
    for (name in listOf("krit.fir.differential.sample", "krit.fir.differential.only")) {
        findProperty(name)?.let { systemProperty(name, it.toString()) }
    }
    maxHeapSize = "2g"
    testLogging {
        events("failed")
        exceptionFormat = org.gradle.api.tasks.testing.logging.TestExceptionFormat.FULL
        showStandardStreams = true
    }
}

// IncrementalPlannerDifferentialTest: about 600 synthetic files and 40 mixed edits; after each one the planned
// check must equal a fresh full check. Tuning: -Pkrit.fir.planner.files=N, -Pkrit.fir.planner.edits=N.
tasks.register<Test>("incrementalPlannerTest") {
    description = "Planner differential: incremental checks equal fresh full checks over a mixed edit run."
    group = "verification"
    useJUnitPlatform { includeTags(plannerTag) }
    testClassesDirs = sourceSets.test.get().output.classesDirs
    classpath = sourceSets.test.get().runtimeClasspath
    dependsOn("jar")
    val pluginJar = tasks.named("jar", Jar::class.java).flatMap { it.archiveFile }
    inputs.file(pluginJar)
    systemProperty("krit.fir.plugin.jar", pluginJar.get().asFile.absolutePath)
    systemProperty("krit.fir.cache.dir", layout.buildDirectory.dir("test-krit-cache").get().asFile.absolutePath)
    for (name in listOf("krit.fir.planner.files", "krit.fir.planner.edits", "krit.fir.planner.staleFraction", "krit.fir.planner.staleMin")) {
        findProperty(name)?.let { systemProperty(name, it.toString()) }
    }
    maxHeapSize = "3g"
    testLogging {
        events("failed")
        exceptionFormat = org.gradle.api.tasks.testing.logging.TestExceptionFormat.FULL
        showStandardStreams = true
    }
}

// IncrementalPlannerBench: p50/p95 per edit, planned vs full. Not a test; run by hand under a lock on a shared machine:
// -Pkrit.fir.bench.files=N (synthetic) or -Pkrit.fir.bench.real=dir1,dir2 (real sources), -Pkrit.fir.bench.edits=N,
// -Pkrit.fir.bench.policy=exclude|default.
tasks.register<Test>("incrementalBench") {
    description = "Timing of planned vs full checks (see IncrementalPlannerBench)."
    group = "verification"
    useJUnitPlatform { includeTags(benchTag) }
    testClassesDirs = sourceSets.test.get().output.classesDirs
    classpath = sourceSets.test.get().runtimeClasspath
    dependsOn("jar")
    outputs.upToDateWhen { false }
    val pluginJar = tasks.named("jar", Jar::class.java).flatMap { it.archiveFile }
    inputs.file(pluginJar)
    systemProperty("krit.fir.plugin.jar", pluginJar.get().asFile.absolutePath)
    systemProperty("krit.fir.cache.dir", layout.buildDirectory.dir("test-krit-cache").get().asFile.absolutePath)
    for (name in listOf("files", "real", "edits", "policy", "out", "classpath", "hashes", "fullEvery")) {
        findProperty("krit.fir.bench.$name")?.let { systemProperty("krit.fir.bench.$name", it.toString()) }
    }
    maxHeapSize = (findProperty("krit.fir.bench.heap") as String?) ?: "6g"
    testLogging {
        events("failed")
        exceptionFormat = org.gradle.api.tasks.testing.logging.TestExceptionFormat.FULL
        showStandardStreams = true
    }
}

// Publish the self-contained shadow jar as the main artifact; its POM must not
// expose implementation dependencies that consumers cannot resolve centrally.
tasks.register<Jar>("sourcesJar") {
    dependsOn(copyKotlinStdlib)
    archiveClassifier.set("sources")
    from(sourceSets.main.get().allSource)
}

tasks.register<Jar>("javadocJar") {
    archiveClassifier.set("javadoc")
}

publishing {
    publications {
        create<MavenPublication>("maven") {
            from(components["shadow"])
            artifactId = "krit-fir"
            artifact(tasks.named("sourcesJar"))
            artifact(tasks.named("javadocJar"))
            pom {
                name.set("Krit FIR oracle and checkers")
                description.set("Krit FIR oracle and checkers — self-contained JVM helper launched by the krit CLI. The fat jar bundles the Apache-2.0 licensed Kotlin compiler.")
                url.set("https://github.com/kaeawc/krit")
                inceptionYear.set("2026")
                licenses {
                    license {
                        name.set("MIT License")
                        url.set("https://opensource.org/licenses/MIT")
                        distribution.set("repo")
                    }
                    license {
                        name.set("Apache License 2.0 (bundled Kotlin compiler / Analysis API)")
                        url.set("https://www.apache.org/licenses/LICENSE-2.0")
                    }
                }
                developers {
                    developer {
                        id.set("kaeawc")
                        name.set("Jason Pearson")
                        email.set("jason.d.pearson@gmail.com")
                        url.set("https://github.com/kaeawc")
                    }
                }
                scm {
                    connection.set("scm:git:https://github.com/kaeawc/krit.git")
                    developerConnection.set("scm:git:ssh://git@github.com/kaeawc/krit.git")
                    url.set("https://github.com/kaeawc/krit")
                }
                issueManagement {
                    system.set("GitHub")
                    url.set("https://github.com/kaeawc/krit/issues")
                }
            }
        }
    }
    repositories {
        maven {
            name = "stagingDir"
            url = layout.buildDirectory.dir("staging-deploy").get().asFile.toURI()
        }
        maven {
            name = "centralPortal"
            url = if (isSnapshot) uri("https://central.sonatype.com/repository/maven-snapshots/")
                else uri("https://ossrh-staging-api.central.sonatype.com/service/local/staging/deploy/maven2/")
            credentials {
                username = System.getenv("SONATYPE_USERNAME").orEmpty()
                password = System.getenv("SONATYPE_PASSWORD").orEmpty()
            }
        }
    }
}

signing {
    val signingKey = System.getenv("SIGNING_KEY")
    val signingPassword = System.getenv("SIGNING_PASSWORD")
    if (!signingKey.isNullOrBlank() && !signingPassword.isNullOrBlank()) {
        useInMemoryPgpKeys(signingKey, signingPassword)
        sign(publishing.publications["maven"])
    }
}

tasks.withType<Sign>().configureEach {
    onlyIf { !isSnapshot }
}

tasks.withType<PublishToMavenRepository>().configureEach {
    if (repository.name == "centralPortal") {
        doFirst {
            if (!isSnapshot) {
                val missing = listOf("SIGNING_KEY", "SIGNING_PASSWORD")
                    .filter { System.getenv(it).isNullOrBlank() }
                if (missing.isNotEmpty()) {
                    throw GradleException("Cannot publish to centralPortal without ${missing.joinToString(" and ")}")
                }
            }
        }
    }
}
