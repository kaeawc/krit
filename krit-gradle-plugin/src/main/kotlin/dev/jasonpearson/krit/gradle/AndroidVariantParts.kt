package dev.jasonpearson.krit.gradle

/** A variant's product flavors, in flavor-dimension order, and its build type (null when it has none). */
internal data class AndroidVariantParts(val flavors: List<String>, val buildType: String?)

/**
 * Splits [variant] into the [flavors] and [buildTypes] the Android extension declares, the way AGP names a variant:
 * `<flavor1><Flavor2>...<BuildType>`. Null when the name does not decompose into them. A longer build type is tried
 * first, and a split is kept only when the rest of the name is a sequence of declared flavors, so flavor
 * `fooBenchmark` with build type `release` splits `fooBenchmarkRelease` even when a `benchmarkRelease` build type
 * exists (#2340).
 */
internal fun splitAndroidVariant(
    variant: String,
    flavors: Collection<String>,
    buildTypes: Collection<String>,
): AndroidVariantParts? {
    if (variant.isEmpty()) return null
    val split = buildTypes.filter { it.isNotEmpty() }.distinct().sortedByDescending { it.length }
        .firstNotNullOfOrNull { buildType ->
            val suffix = buildType.replaceFirstChar(Char::uppercase)
            when {
                variant == buildType -> AndroidVariantParts(emptyList(), buildType)
                variant.length <= suffix.length || !variant.endsWith(suffix) -> null
                else -> splitFlavors(variant.dropLast(suffix.length), flavors)
                    ?.let { AndroidVariantParts(it, buildType) }
            }
        }
    // A module with flavors and no build type in the name (none declared, or a test-only shape).
    return split ?: splitFlavors(variant, flavors)?.takeIf { buildTypes.isEmpty() }
        ?.let { AndroidVariantParts(it, null) }
}

/** [prefix] as a sequence of [flavors]: the first as declared, each later one capitalized. Null when it is not one. */
private fun splitFlavors(prefix: String, flavors: Collection<String>): List<String>? {
    val names = flavors.filter { it.isNotEmpty() }.distinct().sortedByDescending { it.length }
    if (names.isEmpty()) return null
    fun from(start: Int): List<String>? {
        if (start == prefix.length) return emptyList()
        for (flavor in names) {
            val spelled = if (start == 0) flavor else flavor.replaceFirstChar(Char::uppercase)
            if (!prefix.startsWith(spelled, start)) continue
            from(start + spelled.length)?.let { return listOf(flavor) + it }
        }
        return null
    }
    return from(0)
}

/**
 * The source sets AGP merges into [variant]'s production sources besides `main` and the variant's own: each
 * flavor's, the flavor combination's (with two or more flavors) and the build type's. With [parts] unknown, every
 * run of camel-case words in the name except the whole, as the Go side's `VariantNameComponents` derives them;
 * a name that is no source set is skipped when the directories are read.
 */
internal fun androidVariantSourceSets(variant: String, parts: AndroidVariantParts?): List<String> {
    if (parts == null) return camelCaseRuns(variant)
    val combination = if (parts.flavors.size >= 2) {
        listOf(parts.flavors.first() + parts.flavors.drop(1).joinToString("") { it.replaceFirstChar(Char::uppercase) })
    } else emptyList()
    return (parts.flavors + combination + listOfNotNull(parts.buildType)).filter { it != variant }.distinct()
}

/**
 * [variant]'s test source sets for the `test` or `androidTest` [prefix]: `test`, `test<Flavor>`, ...,
 * `test<Variant>`.
 */
internal fun androidTestSourceSets(prefix: String, variant: String, parts: AndroidVariantParts?): List<String> =
    (listOf(prefix) + (androidVariantSourceSets(variant, parts) + variant).map {
        prefix + it.replaceFirstChar(Char::uppercase)
    }).distinct()

private fun camelCaseRuns(name: String): List<String> {
    val words = Regex("[A-Z]?[^A-Z]*").findAll(name).map { it.value }.filter { it.isNotEmpty() }.toList()
    val out = mutableListOf<String>()
    for (i in words.indices) {
        for (j in i + 1..words.size) {
            if (i == 0 && j == words.size) continue
            out += words.subList(i, j).joinToString("").replaceFirstChar(Char::lowercase)
        }
    }
    return out.distinct()
}
