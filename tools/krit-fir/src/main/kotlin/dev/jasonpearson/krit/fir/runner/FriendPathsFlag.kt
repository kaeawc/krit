package dev.jasonpearson.krit.fir.runner

/**
 * The `--friend-path JAR` launch flag (repeatable, one jar per flag): the jars whose `internal`
 * declarations the sources may use, the same list a check request carries in `friendPaths` (#1731, #2199). The type
 * oracle's one-shot runs and daemons take them at launch, so a session started without a check request compiles
 * like the Bazel target. krit detects a jar that understands the flag by this class's presence.
 */
object FriendPathsFlag {
    const val FLAG = "--friend-path"

    /** Every `--friend-path` value in [args], in order. Values are not split, so they match request `friendPaths`. */
    fun parse(args: Array<String>): List<String> =
        args.withIndex()
            .filter { (i, arg) -> arg == FLAG && i + 1 < args.size }
            .map { (i, _) -> args[i + 1] }
            .map { it.trim() }
            .filter { it.isNotEmpty() }
}
