// The parity check's custom rule jar (#2140). //rules builds the same sources
// with krit_rules_library; both use krit-rule-api 0.5.0 from Maven Central.
plugins {
    id("dev.jasonpearson.krit.custom")
}

// krit-rule-api 0.5.0 targets JVM 21; krit-fir, which loads the jar, runs on 21 or newer.
kotlin {
    compilerOptions {
        jvmTarget = org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_21
    }
}

java {
    sourceCompatibility = JavaVersion.VERSION_21
    targetCompatibility = JavaVersion.VERSION_21
}

kritCustomRules {
    ruleApiVersion.set("0.5.0")
    vendorId.set("firsample")
}
