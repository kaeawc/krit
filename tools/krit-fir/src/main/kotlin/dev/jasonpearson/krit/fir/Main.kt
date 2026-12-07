package dev.jasonpearson.krit.fir

import dev.jasonpearson.krit.api.KritFile
import dev.jasonpearson.krit.fir.oracle.FileOffsetTable
import dev.jasonpearson.krit.fir.oracle.OracleResponse
import dev.jasonpearson.krit.fir.plugins.FirOracleResolver
import dev.jasonpearson.krit.fir.plugins.KtFileParser
import dev.jasonpearson.krit.fir.plugins.PluginResponse
import dev.jasonpearson.krit.fir.plugins.PluginRuleRegistry
import dev.jasonpearson.krit.fir.plugins.PluginRuleRunner
import dev.jasonpearson.krit.fir.plugins.ProjectPayloads
import dev.jasonpearson.krit.fir.incremental.BundleStore
import dev.jasonpearson.krit.fir.runner.AnalysisSession
import dev.jasonpearson.krit.fir.incremental.incrementalRecordingFromEnv
import dev.jasonpearson.krit.fir.runner.FriendPathsFlag
import dev.jasonpearson.krit.fir.runner.KotlinCompilerSettings
import dev.jasonpearson.krit.fir.runner.BatchResult
import dev.jasonpearson.krit.fir.runner.CompilerPlugins
import dev.jasonpearson.krit.fir.runner.ModuleSpec
import java.io.File as JavaFile
import dev.jasonpearson.krit.fir.runner.FileRef
import dev.jasonpearson.krit.fir.runner.Finding
import java.io.BufferedReader
import java.io.InputStreamReader
import java.io.PrintWriter
import java.net.InetAddress
import java.net.ServerSocket
import java.net.SocketTimeoutException
import kotlin.system.exitProcess

fun main(args: Array<String>) {
    // `krit-fir --list-rules`: the built-in FIR rule IDs, one per line.
    if (args.contains("--list-rules")) {
        print(listRulesOutput())
        System.out.flush()
        exitProcess(0)
    }
    // `--module-facts-file REQUEST --facts-dir DIR [--module-threads N]`: each module in the request is analyzed
    // on its own against its (built) classpath and its oracle facts are written to DIR, one file per module.
    // Modules do not depend on each other here, so a caller can split a request across processes, and N of them
    // compile at a time in this one (runModuleFacts).
    extractCliValue(args, "--module-facts-file")?.let { path ->
        val request = requireNotNull(
            parseModuleRequest(JavaFile(path).readText(), oneShot = true),
        ) { "Missing modules" }
        val factsDir = requireNotNull(extractCliValue(args, "--facts-dir")) { "--facts-dir is required" }
        val dir = JavaFile(factsDir).also { it.mkdirs() }
        val jvmTarget = request.jvmTarget.ifEmpty { extractCliValue(args, "--jvm-target").orEmpty() }
        // An optional shared FIR check request: each module runs the checkers over its own requested files.
        val check = extractCliValue(args, "--check-request")?.let {
            AnalysisSession.ModuleCheckIndex(parseRequest(JavaFile(it).readText()))
        }
        val threads = extractCliValue(args, "--module-threads")?.toIntOrNull() ?: 1
        runModuleFacts(request.modules, dir, jvmTarget, check, threads)
        exitProcess(0)
    }
    extractCliValue(args, "--modules-file")?.let { path ->
        val request = requireNotNull(parseModuleRequest(JavaFile(path).readText(), oneShot = true)) { "Missing modules" }
        val session = AnalysisSession(request.sourceDirs, request.classpath,
            request.jvmTarget.ifEmpty { extractCliValue(args, "--jvm-target").orEmpty() },
            request.kotlinArgs.ifEmpty { extractCliValues(args, "--kotlin-arg") },
            compilerPlugins = request.compilerPlugins().takeUnless { it.isEmpty } ?: cliCompilerPlugins(args))
        (session.kotlinSettingsWarnings + session.compilerPluginWarnings).forEach { System.err.println(it) }
        try {
            val response = buildCheckResponse(session.analyzeModules(request.id, request.modules,
                request.files.map { it.path }, request.rules.toSet(), request.ruleConfigs, request.testFiles, request.scanPaths,
                request.sdkLevels))
            val output = extractCliValue(args, "--output", "-o")
            if (output == null) println(response) else JavaFile(output).writeText(response)
        } finally {
            session.dispose()
        }
        exitProcess(0)
    }
    val daemon = args.contains("--daemon")
    val portIdx = args.indexOf("--port")
    val port = if (portIdx >= 0 && portIdx + 1 < args.size) args[portIdx + 1].toIntOrNull() ?: -1 else -1
    val parentValue = extractCliValue(args, "--parent-pid")
    val parentPid = parentValue?.toLongOrNull()
    if (("--parent-pid" in args && (parentPid == null || parentPid <= 0))) {
        System.err.println("--parent-pid requires a positive process ID")
        exitProcess(2)
    }

    if (daemon) {
        startParentWatch(parentPid)
        System.err.println("krit-fir daemon starting...")
        val session = createDaemonSession(args)
        val startTime = System.currentTimeMillis()
        if (port >= 0) {
            runDaemonTcp(port, session, startTime, parentPid)
        } else {
            runDaemonStdio(session, startTime)
        }
        // Analysis API and kotlinc start non-daemon threads; force
        // exit after clean shutdown.
        exitProcess(0)
    }

    // One-shot CLI:
    //   krit-fir --sources DIR[,DIR...] --output FILE
    //            [--files LIST_FILE] [--classpath JAR[:JAR...]]
    //            [--friend-path JAR]...
    //            [--cache-deps-out FILE]
    //            [--check-request JSON_FILE --check-out FILE]
    // This is the one-shot arg vector `oracle.InvokeWithFiles` builds on
    // the Go side. The check flags
    // run a `check` request on the same compilation (#739).
    val sources = extractCliSources(args)
    val output = extractCliValue(args, "--output", "-o")
    if (sources.isNullOrEmpty() || output.isNullOrBlank()) {
        printOneShotUsage()
        exitProcess(2)
    }
    val classpath = extractCliClasspath(args)
    val jvmTarget = extractCliValue(args, "--jvm-target").orEmpty()
    runOneShot(
        sources = sources,
        outputPath = output,
        filesListPath = extractCliValue(args, "--files"),
        classpath = classpath,
        jvmTarget = jvmTarget,
        kotlinArgs = extractCliValues(args, "--kotlin-arg"),
        compilerPlugins = cliCompilerPlugins(args),
        friendPaths = FriendPathsFlag.parse(args),
        cacheDepsOutPath = extractCliValue(args, "--cache-deps-out"),
        checkRequestPath = extractCliValue(args, "--check-request"),
        checkOutPath = extractCliValue(args, "--check-out"),
    )
    exitProcess(0)
}

// Sorted rule IDs of every FirRule discovered in this jar, one per line.
internal fun listRulesOutput(): String = FirRuleDiscovery.rules.joinToString("") { it.ruleId + "\n" }

// `internal` so unit tests in the same module can verify the
// arg-vector parser without driving a JVM subprocess.
internal fun extractCliValue(args: Array<String>, vararg flags: String): String? {
    for ((i, arg) in args.withIndex()) {
        if (arg in flags && i + 1 < args.size) return args[i + 1]
    }
    return null
}

/** Every value of a repeatable flag, in order (`--kotlin-arg A --kotlin-arg B`). */
internal fun extractCliValues(args: Array<String>, flag: String): List<String> =
    args.withIndex().filter { (i, arg) -> arg == flag && i + 1 < args.size }.map { (i, _) -> args[i + 1] }

/**
 * The project's compiler plugins from `--compiler-plugin JAR` (repeatable, or one platform path list),
 * `--compiler-plugin-option plugin:<id>:<key>=<value>` (repeatable) and `--compiler-plugin-plain JAR`, the plain twins
 * of embeddable plugin jars (repeatable, or one platform path list).
 */
internal fun cliCompilerPlugins(args: Array<String>): CompilerPlugins = CompilerPlugins.of(
    extractCliValues(args, "--compiler-plugin").flatMap { it.split(java.io.File.pathSeparator) },
    extractCliValues(args, "--compiler-plugin-option"),
    extractCliValues(args, "--compiler-plugin-plain").flatMap { it.split(java.io.File.pathSeparator) },
)

internal fun extractCliSources(args: Array<String>): List<String>? =
    extractCliValue(args, "--sources")
        ?.split(",")
        ?.map { it.trim() }
        ?.filter { it.isNotEmpty() }

internal fun extractCliClasspath(args: Array<String>): List<String> =
    extractCliValue(args, "--classpath", "-cp")
        ?.split(java.io.File.pathSeparator)
        ?.map { it.trim() }
        ?.filter { it.isNotEmpty() }
        .orEmpty()

internal fun createDaemonSession(args: Array<String>): AnalysisSession =
    AnalysisSession(
        extractCliSources(args).orEmpty(), extractCliClasspath(args), extractCliValue(args, "--jvm-target").orEmpty(),
        extractCliValues(args, "--kotlin-arg"),
        compilerPlugins = cliCompilerPlugins(args),
        friendPaths = FriendPathsFlag.parse(args),
    ).also { session -> (session.kotlinSettingsWarnings + session.compilerPluginWarnings).forEach { System.err.println(it) } }

private fun printOneShotUsage() {
    System.err.println(
        """
        |Usage:
        |  krit-fir --daemon [--port N]
        |  krit-fir --modules-file JSON [--output FILE]
        |  krit-fir --sources DIR[,DIR...] --output FILE
        |           [--files LIST_FILE] [--classpath JAR[${java.io.File.pathSeparatorChar}JAR...]]
        |           [--jvm-target VERSION]
        |           [--kotlin-arg ARG]...
        |           [--compiler-plugin JAR]... [--compiler-plugin-option plugin:ID:KEY=VALUE]...
        |           [--friend-path JAR]...
        |           [--cache-deps-out FILE]
        |           [--check-request JSON_FILE --check-out FILE]
        """.trimMargin(),
    )
}

/**
 * Analyzes each of [modules] on its own and writes its oracle facts to [dir], one file per module, with its check
 * response beside it when [check] is set. [threads] modules compile at a time (#1656): the modules do not depend on
 * each other here (their dependencies are built jars or source context), each gets its own compiler session, and the
 * per-compile registries (rule context, oracle collector, rule errors, recording) are thread-local, so a module
 * compiles as it would alone, while the JVM's JIT-compiled compiler and heap are shared. One module's failure is
 * reported as `FACTS id failed` and leaves the others. Each file is written whole or not at all, so a JVM that ends
 * mid-request (see [runConcurrently]) leaves no torn facts for krit to cache.
 */
internal fun runModuleFacts(
    modules: List<ModuleSpec>, dir: JavaFile, jvmTarget: String, check: AnalysisSession.ModuleCheckIndex?, threads: Int,
) {
    val session = AnalysisSession(emptyList(), emptyList(), jvmTarget)
    fun analyze(module: ModuleSpec) {
        val started = System.nanoTime()
        val name = module.id.replace(Regex("[^A-Za-z0-9._-]"), "_")
        // Compiler failures are not a closed set; one bad module must not stop the others.
        @Suppress("TooGenericExceptionCaught")
        val facts = try {
            session.analyzeModuleFacts(module, check)
        } catch (e: Exception) {
            val reason = e.message?.lineSequence()?.firstOrNull()
            System.err.println("FACTS\t${module.id}\tfailed\t$reason")
            return
        }
        val checked = facts.check
        val noCheck = facts.noCheck
        if (checked != null) writeWhole(JavaFile(dir, "$name.check.json"), buildCheckResponse(checked))
        // The FACTS lines on stderr are the protocol krit reads; this is not diagnostic logging.
        @Suppress("PrintlnInProduction")
        if (noCheck != null) {
            val kind = if (facts.retry) "check-failed" else "no-check"
            System.err.println("FACTS\t${module.id}\t$kind\t$noCheck")
        }
        val oracle = dev.jasonpearson.krit.fir.oracle.OracleResponse.buildOneShot(facts.outcome.result)
        writeWhole(JavaFile(dir, "$name.json"), oracle)
        System.err.println("FACTS\t${module.id}\tok\t${(System.nanoTime() - started) / 1_000_000}")
    }
    runConcurrently(modules, threads, ::analyze)
}

/** Writes [text] to a temporary file beside [file] and renames it into place. */
private fun writeWhole(file: JavaFile, text: String) {
    val tmp = JavaFile(file.parentFile, "${file.name}.tmp")
    tmp.writeText(text)
    java.nio.file.Files.move(tmp.toPath(), file.toPath(), java.nio.file.StandardCopyOption.ATOMIC_MOVE)
}

/**
 * Runs [action] on each of [items], [threads] at a time. An error thrown by one (an OutOfMemoryError, say) ends the
 * run as it would on one thread: the items not yet started never start, and it is rethrown at once. The threads are
 * daemons, so items still running do not keep the JVM alive once the caller gives up.
 */
internal fun <T> runConcurrently(items: List<T>, threads: Int, action: (T) -> Unit) {
    val workers = threads.coerceIn(1, items.size.coerceAtLeast(1))
    if (workers == 1) {
        items.forEach(action)
        return
    }
    val pool = java.util.concurrent.Executors.newFixedThreadPool(workers) { task ->
        Thread(task, "krit-module").apply { isDaemon = true }
    }
    // Set by the first item that throws, before the caller hears of it, so no thread starts another.
    val stopped = java.util.concurrent.atomic.AtomicBoolean()
    try {
        val done = java.util.concurrent.ExecutorCompletionService<Unit>(pool)
        items.forEach { item ->
            done.submit {
                if (stopped.get()) return@submit
                var finished = false
                try {
                    action(item)
                    finished = true
                } finally {
                    if (!finished) stopped.set(true)
                }
            }
        }
        repeat(items.size) {
            try { done.take().get() } catch (e: java.util.concurrent.ExecutionException) {
                pool.shutdownNow()
                throw e.cause ?: e
            }
        }
    } finally {
        pool.shutdown()
    }
}

internal fun runOneShot(
    sources: List<String>,
    outputPath: String,
    filesListPath: String?,
    classpath: List<String>,
    jvmTarget: String = "",
    kotlinArgs: List<String> = emptyList(),
    compilerPlugins: CompilerPlugins = CompilerPlugins.EMPTY,
    friendPaths: List<String> = emptyList(),
    cacheDepsOutPath: String?,
    checkRequestPath: String? = null,
    checkOutPath: String? = null,
    incremental: Boolean = incrementalRecordingFromEnv(),
    snapshotRoot: java.io.File? = null,
) {
    // A check request rides on the oracle's compilation when both compile the
    // same sources; otherwise --check-out is left empty and the caller checks
    // on its own.
    val checkRequest = if (checkRequestPath.isNullOrBlank() || checkOutPath.isNullOrBlank()) {
        null
    } else {
        parseRequest(java.io.File(checkRequestPath).readText())
    }
    // This process exits after one compile: a check with nowhere to persist its incremental state (--no-cache, no
    // repository) would build a snapshot only to drop it, so it records nothing, as the daemon's check does (#1599).
    val keepIncremental = incremental && (checkRequest == null || checkRequest.incrementalDir != null)
    val session = AnalysisSession(
        sources, classpath, jvmTarget, kotlinArgs, incrementalRecording = keepIncremental, incrementalPlanning = keepIncremental,
        compilerPlugins = compilerPlugins, generatedSourceDirs = checkRequest?.generatedSourceDirs,
        // A riding check request's friends win, as they would on a daemon; otherwise the launch flags apply (#2199).
        friendPaths = checkRequest?.friendPaths.orEmpty().ifEmpty { friendPaths },
    ).also { it.snapshotRootOverride = snapshotRoot }
    (session.kotlinSettingsWarnings + session.compilerPluginWarnings).forEach { System.err.println(it) }
    val files = if (filesListPath.isNullOrBlank()) {
        emptyList()
    } else {
        // `--files` is a newline-delimited list of absolute paths to
        // restrict analysis to.
        java.io.File(filesListPath).readLines().map { it.trim() }.filter { it.isNotEmpty() }
    }
    val (outcome, checked) = if (checkRequest == null) {
        session.analyzeFull(files) to null
    } else {
        AotSelfCheck.prepare()
        session.analyzeWithCheck(files, checkRequest)
    }
    // The cache-deps and check files are written first: the Go caller treats
    // a non-empty --output as "done" and may stop waiting for the process
    // after a grace period, so they must already be on disk by then.
    val sharedCheck = checked?.let { markSharedCheck(buildCheckResponse(it)) }
    if (sharedCheck != null && !checkOutPath.isNullOrBlank()) {
        java.io.File(checkOutPath).writeText(sharedCheck)
    }
    if (!cacheDepsOutPath.isNullOrBlank()) {
        java.io.File(cacheDepsOutPath).writeText(
            dev.jasonpearson.krit.fir.oracle.OracleResponse.buildCacheDeps(outcome.cacheDeps),
        )
    }
    // The process ends after this run, so the incremental bundle a shared check compile left pending (#880) is
    // written now, and before --output for the same reason as the files above; the snapshot directory goes with
    // the session.
    try {
        session.dispose()
    } catch (e: Exception) {
        System.err.println("krit-fir: could not write the incremental bundle (${e.message})")
    }
    java.io.File(outputPath).writeText(dev.jasonpearson.krit.fir.oracle.OracleResponse.buildOneShot(outcome.result))
    System.err.println("Wrote $outputPath")
}

// ── Daemon modes ──────────────────────────────────────────────────────────────

fun runDaemonStdio(initialSession: AnalysisSession, startTime: Long) {
    var session = initialSession
    System.err.println("Session ready. Waiting for requests on stdin...")
    println("""{"ready":true}""")
    System.out.flush()

    val reader = BufferedReader(InputStreamReader(System.`in`))
    while (true) {
        val line = reader.readLine() ?: break
        val trimmed = line.trim()
        if (trimmed.isEmpty()) continue

        val result = handleRequestLine(trimmed, session, startTime)
        when (result) {
            is RequestResult.Response -> { println(result.json); System.out.flush() }
            is RequestResult.ParseError -> { println(result.json); System.out.flush() }
            is RequestResult.SessionRebuilt -> {
                session = result.newSession
                println(result.json)
                System.out.flush()
            }
            is RequestResult.Shutdown -> {
                println(result.json)
                System.out.flush()
                session.dispose()
                System.err.println("Daemon shutting down.")
                return
            }
        }
    }
    session.dispose()
    System.err.println("Daemon exiting (stdin closed).")
}

fun runDaemonTcp(port: Int, initialSession: AnalysisSession, startTime: Long, parentPid: Long? = null) {
    var session = initialSession
    // Bind 127.0.0.1, the address the Go client dials. A wildcard
    // bind doesn't stop another process from binding 127.0.0.1 on the same
    // port on macOS and the BSDs, and the more specific bind then takes the
    // client's connections: krit read an HTTP server's "400 Bad Request" as
    // krit-fir's reply (#2017). It also kept the daemon reachable from other
    // hosts.
    val serverSocket = ServerSocket(port, 50, InetAddress.getByName("127.0.0.1"))
    val actualPort = serverSocket.localPort
    System.err.println("Session ready. TCP server listening on port $actualPort")
    println("""{"ready":true,"port":$actualPort}""")
    System.out.flush()

    serverSocket.soTimeout = daemonIdleMillis(parentPid)

    while (true) {
        val client = try {
            serverSocket.accept()
        } catch (_: SocketTimeoutException) {
            System.err.println("Daemon idle timeout, shutting down.")
            break
        }

        System.err.println("Client connected: ${client.remoteSocketAddress}")
        try {
            // A client that connects but never sends a request would otherwise
            // hold the single-client loop open past the idle shutdown. Bound
            // only the first read: established clients (krit serve, the LSP)
            // keep idle connections open on purpose between requests.
            client.soTimeout = daemonIdleMillis(parentPid)
            val reader = BufferedReader(InputStreamReader(client.getInputStream()))
            val writer = PrintWriter(client.getOutputStream(), true)
            var shutdownRequested = false

            while (true) {
                val line = reader.readLine() ?: break
                client.soTimeout = 0
                val trimmed = line.trim()
                if (trimmed.isEmpty()) continue

                val result = handleRequestLine(trimmed, session, startTime)
                when (result) {
                    is RequestResult.Response -> writer.println(result.json)
                    is RequestResult.ParseError -> writer.println(result.json)
                    is RequestResult.SessionRebuilt -> { session = result.newSession; writer.println(result.json) }
                    is RequestResult.Shutdown -> { writer.println(result.json); shutdownRequested = true; break }
                }
            }
            client.close()
            if (shutdownRequested) { System.err.println("Daemon shutting down."); break }
        } catch (e: Exception) {
            System.err.println("Error handling client: ${e.message}")
            try { client.close() } catch (_: Exception) {}
        }
    }
    serverSocket.close()
    session.dispose()
    System.err.println("Daemon exited.")
}

// ── Request dispatch ──────────────────────────────────────────────────────────

sealed class RequestResult {
    data class Response(val json: String) : RequestResult()
    data class ParseError(val json: String) : RequestResult()
    data class SessionRebuilt(val json: String, val newSession: AnalysisSession) : RequestResult()
    data class Shutdown(val json: String) : RequestResult()
}

/**
 * Appends a single `warning` field when something requested was not applied: an
 * unsupported JVM target, or Kotlin compiler settings the allowlist or the
 * embedded compiler cannot honor (plus [extra], e.g. a module's own). Joined so
 * the response keeps one `warning` key; empty means nothing to report.
 */
internal fun withWarnings(
    json: String, session: AnalysisSession, declaredJvmTarget: String, extra: List<String> = emptyList(),
): String {
    val warnings = listOfNotNull(session.jvmTargetWarning.takeIf { declaredJvmTarget.isNotBlank() }) +
        session.kotlinSettingsWarnings + session.compilerPluginWarnings + extra
    if (warnings.isEmpty()) return json
    return json.dropLast(1) + ",\"warning\":" + jsonStr(warnings.distinct().joinToString("; ")) + "}"
}

/** The daemon stderr prefix [withActiveSession] logs when a request rebuilds the session. */
internal const val SESSION_REBUILT_LOG = "krit-fir: session rebuilt"

/**
 * Runs [body] on [session], or on a rebuilt session when the request's inputs
 * changed. The rebuilt session takes over the retained module state up front
 * so module outputs are reused; if [body] throws, that state goes back to
 * [session] (which the caller keeps) and the rebuilt session is disposed.
 */
internal inline fun withActiveSession(
    request: CheckRequest,
    session: AnalysisSession,
    body: (AnalysisSession) -> String,
): RequestResult {
    if (!sessionNeedsRebuild(request, session)) {
        if (session.generatedSourceDirs == null) request.generatedSourceDirs?.let { session.generatedSourceDirs = it }
        return RequestResult.Response(body(session))
    }
    // The daemon log line tells a launch that missed an input from one that matched it (#2199).
    System.err.println("$SESSION_REBUILT_LOG for request ${request.id}: its inputs differ from the session's")
    val rebuilt = session.rebuild(
        request.sourceDirs, request.classpath, request.jvmTarget.ifEmpty { session.jvmTarget },
        request.kotlinArgs.ifEmpty { session.kotlinArgs },
        request.compilerPlugins().takeUnless { it.isEmpty } ?: session.compilerPlugins,
        request.generatedSourceDirs ?: session.generatedSourceDirs,
        request.friendPaths.ifEmpty { session.friendPaths },
    )
    val response = try {
        body(rebuilt)
    } catch (t: Throwable) {
        session.reclaimRetainedState(rebuilt)
        rebuilt.dispose()
        throw t
    }
    session.dispose()
    return RequestResult.SessionRebuilt(response, rebuilt)
}

fun handleRequestLine(trimmed: String, session: AnalysisSession, startTime: Long): RequestResult {
    val request = try {
        parseRequest(trimmed)
    } catch (e: Exception) {
        System.err.println("Failed to parse request: ${e.message}")
        return RequestResult.ParseError("""{"id":null,"error":"Parse error: ${escJson(e.message ?: "unknown")}"}""")
    }

    return try {
        when (request.command) {
            "check", "analyzeModules" -> withActiveSession(request, session) { activeSession ->
                val result = if (request.modules.isNotEmpty()) {
                    // Module scans are not persisted: do not inherit the previous request's root.
                    activeSession.configurePersistence(null)
                    activeSession.analyzeModules(request.id, request.modules, request.files.map { it.path },
                        request.rules.toSet(), request.ruleConfigs, request.testFiles, request.scanPaths,
                        request.sdkLevels)
                } else {
                    activeSession.configurePersistence(BundleStore.trustedRoot(request.incrementalDir))
                    activeSession.check(request.id, request.files, request.rules.toSet(), request.ruleConfigs,
                        request.testFiles, request.scanPaths, request.sdkLevels,
                        // No bundle directory (--no-cache, no repo): nothing would keep the recording.
                        incremental = request.incrementalDir != null)
                }
                withWarnings(buildCheckResponse(result), activeSession, request.jvmTarget, result.warnings)
            }
            "rebuild" -> {
                val start = System.currentTimeMillis()
                val newSession = session.rebuild(
                    request.sourceDirs, request.classpath, request.jvmTarget.ifEmpty { session.jvmTarget },
                    request.kotlinArgs.ifEmpty { session.kotlinArgs },
                    request.compilerPlugins().takeUnless { it.isEmpty } ?: session.compilerPlugins,
                    request.generatedSourceDirs ?: session.generatedSourceDirs,
                    request.friendPaths.ifEmpty { session.friendPaths },
                )
                session.dispose()
                val elapsed = System.currentTimeMillis() - start
                RequestResult.SessionRebuilt(
                    withWarnings("""{"id":${request.id},"result":{"ok":true,"sessionRebuildMs":$elapsed}}""", newSession, request.jvmTarget),
                    newSession,
                )
            }
            "canary" -> RequestResult.Response(handleCanary(request.id, canaryWantsOracleFacts(trimmed)))
            "ping" -> {
                val uptime = System.currentTimeMillis() - startTime
                RequestResult.Response("""{"id":${request.id},"result":{"ok":true,"uptime":$uptime}}""")
            }
            "shutdown" -> RequestResult.Shutdown("""{"id":${request.id},"result":{"ok":true}}""")
            "analyze", "analyzeAll", "analyzeFiles", "analyzeWithDeps" -> withActiveSession(request, session) { activeSession ->
                val analyzeFiles = if (request.command == "analyzeAll") {
                    emptyList()
                } else {
                    request.files.map { it.path }
                }
                // An oracle-only request names the bundle root so a restarted daemon can answer an unchanged module
                // from it (#957). Without one, the root the last check named stays in force.
                request.incrementalDir?.let { activeSession.configurePersistence(BundleStore.trustedRoot(it)) }
                val response = if (request.command == "analyzeWithDeps") {
                    val outcome = activeSession.analyzeFull(analyzeFiles)
                    OracleResponse.buildAnalyzeWithDeps(request.id, outcome.result, outcome.cacheDeps)
                } else {
                    val result = activeSession.analyze(analyzeFiles)
                    OracleResponse.buildAnalyze(request.id, result)
                }
                withWarnings(response, activeSession, request.jvmTarget)
            }
            "analyzeWithCheck" -> withActiveSession(request, session) { activeSession ->
                withWarnings(handleAnalyzeWithCheck(request, activeSession), activeSession, request.jvmTarget)
            }
            "listPlugins" -> {
                val response = try {
                    PluginRuleRegistry.load(request.pluginJars, request.pluginJarDigests)
                    PluginResponse.buildListPlugins(
                        id = request.id,
                        descriptors = PluginRuleRegistry.descriptorsForJars(request.pluginJars),
                        diagnostics = PluginRuleRegistry.diagnosticsForJars(request.pluginJars),
                    )
                } catch (t: Throwable) {
                    """{"id":${request.id},"error":"${escJson(t.message ?: "listPlugins failed")}"}"""
                }
                RequestResult.Response(response)
            }
            "analyzeFile" -> withActiveSession(request, session) { activeSession ->
                withWarnings(handleAnalyzeFile(request, activeSession), activeSession, request.jvmTarget)
            }
            "openPluginSession" -> RequestResult.Response(handleOpenPluginSession(request))
            "analyzePluginFiles" -> withActiveSession(request, session) { activeSession ->
                val response = handleAnalyzePluginFiles(request.id, trimmed, activeSession)
                withWarnings(response, activeSession, request.jvmTarget)
            }
            "closePluginSession" -> RequestResult.Response(handleClosePluginSession(request.id, trimmed))
            else -> RequestResult.Response("""{"id":${request.id},"error":"Unknown command: ${escJson(request.command)}"}""")
        }
    } catch (e: Exception) {
        System.err.println("Error handling ${request.command}: ${e.message}")
        RequestResult.Response("""{"id":${request.id},"error":"${escJson(e.message ?: "unknown")}"}""")
    }
}

/**
 * Decide whether the current request needs a full session rebuild.
 *
 * A request explicitly carrying `sourceDirs` / `classpath` means the
 * caller wants to retarget the analysis surface, so we honor it via
 * rebuild. But the persistent daemon path used by `internal/oracle/
 * daemon.go` ships `analyzeWithDeps` requests with neither field
 * populated — `sourceDirs` was set once when the daemon launched
 * (`--sources …`), and subsequent miss requests only carry the file
 * list. Comparing an empty `request.sourceDirs` to the session's
 * real source roots would mismatch every time, triggering a full
 * K2 FIR session rebuild per request (tens of seconds on a large repo).
 *
 * Empty fields therefore mean "reuse the current session". A
 * non-empty difference is still a rebuild.
 */
internal fun sessionNeedsRebuild(request: CheckRequest, session: AnalysisSession): Boolean {
    val sourceDirsMismatch = request.sourceDirs.isNotEmpty() && request.sourceDirs != session.sourceDirs
    val classpathMismatch = request.classpath.isNotEmpty() && request.classpath != session.classpath
    val jvmTargetMismatch = request.jvmTarget.isNotEmpty() && request.jvmTarget != session.jvmTarget
    // Settings are compared by their effective (allowlist-filtered) identity, so
    // an argument reordering or a rejected extra does not rebuild the session.
    val kotlinSettingsMismatch = request.kotlinArgs.isNotEmpty() &&
        KotlinCompilerSettings.parse(request.kotlinArgs).identity != session.kotlinSettings.identity
    // Compiler plugins follow the same rule: absent keeps the session's, a different set rebuilds it.
    val compilerPluginsMismatch = request.compilerPluginClasspath.isNotEmpty() &&
        request.compilerPlugins().identity != session.compilerPlugins.identity
    // A session that has no generated roots yet (started from CLI flags) takes the request's without a rebuild
    // (withActiveSession); one that has them rebuilds when they differ (#1998).
    val generatedMismatch = request.generatedSourceDirs != null && session.generatedSourceDirs != null &&
        request.generatedSourceDirs.sorted() != session.generatedSourceDirs!!.sorted()
    // Friend paths (#1731) follow the same rule.
    val friendPathsMismatch = request.friendPaths.isNotEmpty() && request.friendPaths != session.friendPaths
    return sourceDirsMismatch || classpathMismatch || jvmTargetMismatch || kotlinSettingsMismatch ||
        compilerPluginsMismatch || generatedMismatch || friendPathsMismatch
}

// ── Request model ─────────────────────────────────────────────────────────────

data class CheckRequest(
    val id: Long,
    val command: String,
    val files: List<FileRef> = emptyList(),
    val sourceDirs: List<String> = emptyList(),
    // The roots the Gradle model lists as generated (MultiplatformSources.generatedCommonRoots); null when the
    // request does not say.
    val generatedSourceDirs: List<String>? = null,
    val classpath: List<String> = emptyList(),
    val jvmTarget: String = "",
    // The project's Kotlin compiler settings as compiler arguments
    // (-language-version=2.0, -opt-in=x, -Xfoo); re-filtered through
    // KotlinCompilerSettings' allowlist. Empty means "keep the session's".
    val kotlinArgs: List<String> = emptyList(),
    // The project's Kotlin compiler plugin jars and their `plugin:<id>:<key>=<value>` options (see
    // CompilerPlugins). A krit-owned field, never a compiler argument. Empty means "keep the session's".
    val compilerPluginClasspath: List<String> = emptyList(),
    val compilerPluginOptions: List<String> = emptyList(),
    // Plain twins of the embeddable plugin jars (CompilerPlugins.plainTwins), tried when an embeddable jar does not
    // load.
    val compilerPluginClasspathPlain: List<String> = emptyList(),
    // Jars whose internal declarations the sources may use (-Xfriend-paths, a Bazel target's associates). A
    // krit-owned field, never a compiler argument. Empty means "keep the session's".
    val friendPaths: List<String> = emptyList(),
    val rules: List<String> = emptyList(),
    val ruleConfigs: Map<String, Map<String, Any?>> = emptyMap(),
    // Requested files krit classifies as test files (scanner.IsTestFile on the
    // Go side), spelled as in `files`; exposed to checkers via FirRule.isTestFile.
    val testFiles: Set<String> = emptySet(),
    // Requested file (spelled as in `files`) -> the scan's own spelling of it,
    // when the two differ; exposed to checkers via FirRule.scanPath.
    val scanPaths: Map<String, String> = emptyMap(),
    // Requested file (spelled as in `files`) -> the minSdk / targetSdk Go
    // resolved for it, for the files with a known level; exposed to checkers
    // via FirRule.minSdkFor / FirRule.targetSdkFor.
    val sdkLevels: Map<String, SdkLevels> = emptyMap(),
    // Plugin-rule jar paths, from the `"jars"` array in
    // `listPlugins` / `analyzeFile` requests.
    val pluginJars: List<String> = emptyList(),
    // SHA-256 of each plugin jar as the Go side fingerprinted it, from `"jarDigests"`; "" or absent skips the check.
    val pluginJarDigests: List<String> = emptyList(),
    // analyzeFile (plugin-rule execution) payload.
    val path: String? = null,
    val source: String? = null,
    val ruleIds: List<String>? = null,
    // Project-scope facts shipped on analyzeFile. Each field is null
    // when the corresponding top-level JSON key is absent; the Go
    // side only sends a key when it has facts to ship, so rules that
    // declared the matching `NEEDS_*` capability see the data when
    // it's available and null when the project doesn't have any
    // (e.g. NEEDS_MANIFEST on a pure-Kotlin library).
    val projectPayloads: ProjectPayloads = ProjectPayloads.EMPTY,
    val modules: List<ModuleSpec> = emptyList(),
    // `check` only: the directory the incremental bundle may be persisted in
    // ({repo}/.krit/fir-incremental). Absent (no repo, `--no-cache`) means the
    // session neither reads nor writes one.
    val incrementalDir: String? = null,
    // `analyzeWithCheck` only: the `check` request the oracle compile also
    // answers (#810), carried under the `kritSharedCheck` key.
    val sharedCheck: CheckRequest? = null,
) {
    /** The request's compiler plugins, validated. */
    fun compilerPlugins(): CompilerPlugins =
        CompilerPlugins.of(compilerPluginClasspath, compilerPluginOptions, compilerPluginClasspathPlain)
}

/** The key an `analyzeWithCheck` request carries its embedded check request under. */
internal const val SHARED_CHECK_KEY = "kritSharedCheck"

internal class LiftedSharedCheck(val block: String, val rest: String)

/**
 * Lifts the embedded check object out of [request]: only a real key of the
 * request object or its `params` object (depth at most 2), found by scanning
 * with string and nesting state, so the token inside an array element or a
 * deeper map key (`callFilterLexicalHintsByCallee`) is never taken. The block
 * is replaced by `null` in `rest`. Null when the key is absent; a key whose
 * object is malformed is an error, never a leak into the outer request.
 */
internal fun liftSharedCheck(request: String): LiftedSharedCheck? {
    val containers = ArrayList<Char>()
    var i = 0
    while (i < request.length) {
        val c = request[i]
        when {
            c == '"' -> {
                var j = i + 1
                var escaped = false
                while (j < request.length) {
                    val d = request[j]
                    if (escaped) escaped = false else if (d == '\\') escaped = true else if (d == '"') break
                    j++
                }
                require(j < request.length) { "Unterminated string in request" }
                var after = j + 1
                while (after < request.length && request[after].isWhitespace()) after++
                val isKey = containers.lastOrNull() == '{' && after < request.length && request[after] == ':'
                if (isKey && containers.size <= 2 && request.substring(i + 1, j) == SHARED_CHECK_KEY) {
                    var v = request.indexOf(':', j) + 1
                    while (v < request.length && request[v].isWhitespace()) v++
                    if (v < request.length && request[v] == '{') {
                        val end = matchingBrace(request, v)
                        require(end > 0) { "Malformed $SHARED_CHECK_KEY object" }
                        return LiftedSharedCheck(
                            request.substring(v, end + 1),
                            request.substring(0, v) + "null" + request.substring(end + 1),
                        )
                    }
                    if (request.startsWith("null", v)) {
                        i = j // already lifted
                    } else {
                        throw IllegalArgumentException("$SHARED_CHECK_KEY must be an object")
                    }
                }
                i = j
            }
            c == '{' || c == '[' -> containers.add(c)
            c == '}' || c == ']' -> if (containers.isNotEmpty()) containers.removeAt(containers.size - 1)
        }
        i++
    }
    return null
}

private fun matchingBrace(s: String, open: Int): Int {
    var depth = 0
    var inString = false
    var escaped = false
    for (k in open until s.length) {
        val c = s[k]
        if (inString) {
            if (escaped) escaped = false else if (c == '\\') escaped = true else if (c == '"') inString = false
            continue
        }
        when (c) {
            '"' -> inString = true
            '{' -> depth++
            '}' -> { depth--; if (depth == 0) return k }
        }
    }
    return -1
}

fun parseRequest(request: String, liftEmbedded: Boolean = true): CheckRequest {
    // The rest of this parser reads fields nest-blind, so the embedded check
    // request is lifted out first and parsed on its own.
    if (liftEmbedded && "\"$SHARED_CHECK_KEY\"" in request) {
        val lifted = liftSharedCheck(request)
        if (lifted != null) {
            // The block is a `check` request without its `command` (an older jar
            // would prefer that over the outer `method`), so it is restored here.
            val block = lifted.block.replaceFirst("{", "{\"command\":\"check\",")
            return parseRequest(lifted.rest).copy(sharedCheck = parseRequest(block, liftEmbedded = false))
        }
    }
    if ("\"modules\"" in request) parseModuleRequest(request)?.let { return it }
    val ruleConfigs = parseFirRuleConfigs(request)
    val testFiles = parseFirTestFiles(request)
    val scanPaths = parseFirScanPaths(request)
    val sdkLevels = parseFirSdkLevels(request)
    // Field extraction below is nest-blind, and rule option names are
    // user-chosen, so blank out the ruleConfigs object first: an option named
    // `classpath` or `path` must never be read as the request's own field.
    // The scanPaths and sdkLevels objects are keyed by paths; blank them too.
    val json = withoutObjectBlock(withoutObjectBlock(withoutObjectBlock(request, "ruleConfigs"), "scanPaths"), "sdkLevels")
    val id = extractLong(json, "id") ?: throw IllegalArgumentException("Missing 'id' field")
    // Accept either `command` (krit-fir's native shape) or `method` (the
    // oracle.Daemon shape used by internal/oracle/daemon.go when it routes
    // small miss requests through the persistent daemon). The two
    // protocols are otherwise wire-compatible: regex-based field
    // extraction is nest-blind, so fields like `files` / `sourceDirs`
    // get picked up whether they live at the top level (krit-fir) or
    // inside a `params` object (oracle.Daemon), and the response shape
    // (id + result + optional errors/cacheDeps) is already shared.
    val command = extractString(json, "command")
        ?: extractString(json, "method")
        ?: throw IllegalArgumentException("Missing 'command' / 'method' field")
    val sourceDirs = extractStringArray(json, "sourceDirs") ?: emptyList()
    val generatedSourceDirs = extractStringArray(json, "generatedSourceDirs")
    val classpath = extractStringArray(json, "classpath") ?: emptyList()
    val jvmTarget = extractString(json, "jvmTarget").orEmpty()
    val kotlinArgs = extractStringArray(json, "kotlinArgs") ?: emptyList()
    val compilerPluginClasspath = extractStringArray(json, "compilerPluginClasspath") ?: emptyList()
    val compilerPluginOptions = extractStringArray(json, "compilerPluginOptions") ?: emptyList()
    val compilerPluginClasspathPlain = extractStringArray(json, "compilerPluginClasspathPlain").orEmpty()
    val friendPaths = extractStringArray(json, "friendPaths").orEmpty()
    val incrementalDir = extractString(json, "incrementalDir")?.takeIf { it.isNotBlank() }
    val rules = extractStringArray(json, "rules") ?: emptyList()
    val pluginJars = extractStringArray(json, "jars") ?: emptyList()
    val pluginJarDigests = extractStringArray(json, "jarDigests").orEmpty()
    val ruleIds = extractStringArray(json, "ruleIds")
    val path = extractString(json, "path")
    val source = extractString(json, "source")
    val files = extractFileRefs(json)
    val carriesPayloads = command == "analyzeFile" || command == "openPluginSession"
    val payloads = if (carriesPayloads) ProjectPayloads.parse(json) else ProjectPayloads.EMPTY
    return CheckRequest(
        id = id, command = command, files = files, sourceDirs = sourceDirs, generatedSourceDirs = generatedSourceDirs,
        classpath = classpath,
        jvmTarget = jvmTarget, kotlinArgs = kotlinArgs, compilerPluginClasspath = compilerPluginClasspath,
        compilerPluginOptions = compilerPluginOptions, compilerPluginClasspathPlain = compilerPluginClasspathPlain,
        friendPaths = friendPaths, rules = rules, ruleConfigs = ruleConfigs, testFiles = testFiles,
        scanPaths = scanPaths, sdkLevels = sdkLevels, pluginJars = pluginJars, pluginJarDigests = pluginJarDigests,
        path = path, source = source,
        ruleIds = ruleIds, projectPayloads = payloads, incrementalDir = incrementalDir,
    )
}

private fun withoutObjectBlock(json: String, key: String): String {
    val block = dev.jasonpearson.krit.fir.plugins.PayloadParsers.extractObjectBlock(json, key) ?: return json
    val start = json.indexOf(block, json.indexOf("\"$key\"").coerceAtLeast(0))
    if (start < 0) return json
    return json.substring(0, start) + "{}" + json.substring(start + block.length)
}

/**
 * `analyzeWithCheck` (#810): the oracle's `analyze` (every file when `files` is
 * empty) plus, when the request carries a `kritSharedCheck`, the rule check of
 * that request from the same compilation. The response is `analyze`'s with a
 * sibling `check` field: the `check` response, or null when the compile could
 * not be shared and the caller has to check on its own.
 */
internal fun handleAnalyzeWithCheck(request: CheckRequest, session: AnalysisSession): String {
    val files = request.files.map { it.path }
    val check = request.sharedCheck
    if (check == null) return OracleResponse.buildAnalyze(request.id, session.analyze(files))
    AotSelfCheck.prepare()
    val (outcome, checked) = session.analyzeWithCheck(files, check)
    val oracle = OracleResponse.buildAnalyze(request.id, outcome.result)
    val shared = checked?.let { markSharedCheck(withWarnings(buildCheckResponse(it), session, check.jvmTarget, it.warnings)) }
    return oracle.dropLast(1) + ",\"check\":" + (shared ?: "null") + "}"
}

internal fun handleAnalyzeFile(request: CheckRequest, session: AnalysisSession): String {
    val path = request.path
    if (path.isNullOrBlank()) {
        return """{"id":${request.id},"error":"analyzeFile requires path"}"""
    }
    return try {
        PluginRuleRegistry.load(request.pluginJars, request.pluginJarDigests)
        val text = request.source ?: try {
            JavaFile(path).readText()
        } catch (t: Throwable) {
            return """{"id":${request.id},"error":"analyzeFile could not read source for ${escJson(path)}: ${escJson(t.message ?: "io error")}"}"""
        }
        if (text.isBlank()) {
            return """{"id":${request.id},"error":"analyzeFile could not resolve source for ${escJson(path)}"}"""
        }

        // Run the K2 oracle pass against this file so the resolver
        // has FIR data to answer queries from. The pass populates
        // `expressions` keyed by `"line:col"` for every resolved
        // function call AND `lambdaSuspendByLineCol` for every
        // visited lambda — the two maps the FirOracleResolver looks
        // up. If the K2 pass crashes we still want plugin rules to
        // run; fall back to empty maps and a resolver that returns
        // null/false.
        val (expressions, lambdaSuspendByKey) = try {
            val result = session.analyze(listOf(path))
            val filePayload = result.files[path]
            (filePayload?.expressions ?: emptyMap<String, dev.jasonpearson.krit.fir.oracle.ExpressionPayload>()) to
                (filePayload?.lambdaSuspendByLineCol ?: emptyMap<String, Boolean>())
        } catch (t: Throwable) {
            System.err.println("analyzeFile oracle pass failed: ${t.message}")
            emptyMap<String, dev.jasonpearson.krit.fir.oracle.ExpressionPayload>() to emptyMap<String, Boolean>()
        }
        val offsets = FileOffsetTable(text)
        val resolver = FirOracleResolver(expressions, offsets, lambdaSuspendByKey)

        // Parse PSI off the request payload (not off disk) so an
        // in-flight edit shipped via `request.source` is reflected
        // in the KtFile the rule sees. The parser's Disposable holds
        // the IntelliJ infrastructure for the request lifetime.
        val parsed = KtFileParser.parse(text, pathHint = path)
        try {
            val file = KritFile(path = path, text = text, ktFile = parsed.ktFile)
            val outcome = PluginRuleRunner.run(
                file = file,
                ruleIds = request.ruleIds,
                ruleConfigs = request.ruleConfigs,
                resolver = resolver,
                projectPayloads = request.projectPayloads,
            )
            PluginResponse.buildAnalyzeFile(request.id, outcome.findings, outcome.errors)
        } finally {
            parsed.close()
        }
    } catch (t: Throwable) {
        """{"id":${request.id},"error":"${escJson(t.message ?: "analyzeFile failed")}"}"""
    }
}

// ── Response building ─────────────────────────────────────────────────────────

fun buildCheckResponse(result: BatchResult): String {
    val findingsJson = result.findings.joinToString(",") { f ->
        """{"path":${jsonStr(f.path)},"line":${f.line},"col":${f.col},"rule":${jsonStr(f.rule)},"severity":${jsonStr(f.severity)},"message":${jsonStr(f.message)},"confidence":${f.confidence}}"""
    }

    val crashedJson = result.crashed.entries.joinToString(",", "{", "}") { (k, v) ->
        "${jsonStr(k)}:${jsonStr(v)}"
    }

    val errorFilesJson = result.errorFiles.entries.joinToString(",", "{", "}") { (k, v) ->
        "${jsonStr(k)}:${jsonStr(v)}"
    }

    // Rule id -> file -> the exception that rule's checker threw on the file.
    val ruleErrorsJson = result.ruleErrors.entries.joinToString(",", "{", "}") { (rule, byPath) ->
        jsonStr(rule) + ":" + byPath.entries.joinToString(",", "{", "}") { (k, v) -> "${jsonStr(k)}:${jsonStr(v)}" }
    }

    val rulesJson = result.rules.joinToString(",", "[", "]") { jsonStr(it) }
    val moduleJson = if (result.modules.isEmpty()) "" else {
        val statuses = result.modules.joinToString(",", "[", "]") {
            """{"id":${jsonStr(it.id)},"mode":${jsonStr(it.mode)},"firstError":${it.firstError?.let(::jsonStr) ?: "null"}}"""
        }
        val deciding = result.decidingModules.entries.joinToString(",", "{", "}") { (path, module) -> "${jsonStr(path)}:${jsonStr(module)}" }
        """, "modules":$statuses,"decidingModules":$deciding"""
    }
    // How the incremental planner served the check, when it ran: "incremental", or "full" with the reason.
    val planJson = result.plan?.let { plan ->
        val reason = plan.reason?.let { ""","reason":${jsonStr(it)}""" }.orEmpty() +
            plan.detail?.let { ""","detail":${jsonStr(it)}""" }.orEmpty() +
            plan.snapshot?.let { ""","snapshot":${jsonStr(it)}""" }.orEmpty()
        ""","incremental":{"path":${jsonStr(plan.path)}$reason,"dirtyFiles":${plan.dirtyFiles},"totalMs":${plan.totalMillis}}"""
    }.orEmpty()
    return """{"id":${result.id},"succeeded":${result.succeeded},"skipped":${result.skipped},"findings":[$findingsJson],"rules":$rulesJson,"crashed":$crashedJson,"errorFiles":$errorFilesJson,"ruleErrors":$ruleErrorsJson$moduleJson$planJson}"""
}

// ── Minimal JSON parsing (no external deps) ───────────────────────────────────

fun extractLong(json: String, key: String): Long? =
    Regex(""""$key"\s*:\s*(\d+)""").find(json)?.groupValues?.get(1)?.toLongOrNull()

fun extractString(json: String, key: String): String? =
    Regex(""""$key"\s*:\s*"([^"\\]*(?:\\.[^"\\]*)*)"""").find(json)
        ?.groupValues?.get(1)?.let(::unescapeJsonString)

/**
 * Decodes the body of a JSON string literal (the text between its quotes).
 * Every JSON escape is honoured: an `analyzeFile` request ships the file's
 * source as one string, so `\n` must become a real newline for line numbers
 * and PSI offsets to match the file on disk.
 */
fun unescapeJsonString(raw: String): String {
    if ('\\' !in raw) return raw
    val sb = StringBuilder(raw.length)
    var i = 0
    while (i < raw.length) {
        val c = raw[i]
        if (c != '\\' || i + 1 >= raw.length) {
            sb.append(c)
            i++
            continue
        }
        when (val esc = raw[i + 1]) {
            'n' -> sb.append('\n')
            'r' -> sb.append('\r')
            't' -> sb.append('\t')
            'b' -> sb.append('\b')
            'f' -> sb.append('\u000C')
            'u' -> {
                val code = raw.substring(i + 2, minOf(i + 6, raw.length)).takeIf { it.length == 4 }?.toIntOrNull(16)
                if (code == null) {
                    sb.append(esc)
                } else {
                    sb.append(code.toChar())
                    i += 4
                }
            }
            else -> sb.append(esc) // '"', '\\', '/', and anything unexpected
        }
        i += 2
    }
    return sb.toString()
}

fun extractStringArray(json: String, key: String): List<String>? {
    val open = Regex(""""$key"\s*:\s*\[""").find(json) ?: return null
    val start = open.range.last + 1
    val end = closingBracket(json, start)
    if (end < 0) return null
    val arrayBody = json.substring(start, end)
    if (arrayBody.isBlank()) return emptyList()
    return Regex(""""([^"\\]*(?:\\.[^"\\]*)*)"""").findAll(arrayBody).map {
        unescapeJsonString(it.groupValues[1])
    }.toList()
}

/** The index of the first `]` at or after [from] that is outside a string literal, or -1. */
private fun closingBracket(json: String, from: Int): Int {
    var inString = false
    var escaped = false
    for (i in from until json.length) {
        val c = json[i]
        when {
            escaped -> escaped = false
            inString && c == '\\' -> escaped = true
            c == '"' -> inString = !inString
            !inString && c == ']' -> return i
        }
    }
    return -1
}

fun extractFileRefs(json: String): List<FileRef> {
    val filesKey = Regex(""""files"\s*:\s*\[""").find(json) ?: return emptyList()
    val arrStart = filesKey.range.last
    // Brackets inside string values (a path such as `src/[id]/Foo.kt`) must not
    // move the depth counter, so string contents and escapes are skipped.
    var depth = 0
    var arrEnd = arrStart
    var inString = false
    var escaped = false
    for (i in arrStart until json.length) {
        val c = json[i]
        if (inString) {
            when {
                escaped -> escaped = false
                c == '\\' -> escaped = true
                c == '"' -> inString = false
            }
            continue
        }
        when (c) {
            '"' -> inString = true
            '[' -> depth++
            ']' -> { depth--; if (depth == 0) { arrEnd = i; break } }
        }
    }
    val arrBody = json.substring(arrStart + 1, arrEnd)
    // internal/oracle/daemon.go sends incremental analyzeWithDeps misses as
    // a plain []string. The native krit-fir check protocol instead uses
    // [{"path": ..., "contentHash": ...}], so accept both wire shapes.
    // Treating the Go shape as an empty list silently turns a <=8-file daemon
    // request into a no-op and drops compiler diagnostics from projection.
    return splitJsonArrayElements(arrBody).mapNotNull { element ->
        when {
            element.startsWith("{") ->
                FileRef(extractString(element, "path") ?: "", extractString(element, "contentHash") ?: "")
            element.startsWith("\"") && element.length >= 2 ->
                FileRef(unescapeJsonString(element.substring(1, element.length - 1)))
            else -> null
        }
    }
}

// Splits a JSON array body into its top-level elements. String contents are
// skipped so braces, brackets, or commas inside a path (`src/{generated}/A.kt`)
// can neither split an element nor be mistaken for an object.
internal fun splitJsonArrayElements(body: String): List<String> {
    val elements = mutableListOf<String>()
    var depth = 0
    var inString = false
    var escaped = false
    var start = 0
    for (i in body.indices) {
        val c = body[i]
        if (inString) {
            when {
                escaped -> escaped = false
                c == '\\' -> escaped = true
                c == '"' -> inString = false
            }
            continue
        }
        when (c) {
            '"' -> inString = true
            '{', '[' -> depth++
            '}', ']' -> depth--
            ',' -> if (depth == 0) {
                elements += body.substring(start, i).trim()
                start = i + 1
            }
        }
    }
    body.substring(start).trim().takeIf { it.isNotEmpty() }?.let { elements += it }
    return elements
}

/**
 * JSON string-body escaping. Every control character is escaped: responses are
 * newline-delimited, so a raw newline in a message would split the response
 * and the Go client would drop the whole reply.
 */
fun escJson(s: String): String {
    val out = StringBuilder(s.length + 8)
    for (c in s) {
        when {
            c == '\\' -> out.append("\\\\")
            c == '"' -> out.append("\\\"")
            c == '\n' -> out.append("\\n")
            c == '\r' -> out.append("\\r")
            c == '\t' -> out.append("\\t")
            c.code < 0x20 -> out.append("\\u").append(String.format("%04x", c.code))
            else -> out.append(c)
        }
    }
    return out.toString()
}
fun jsonStr(s: String): String = "\"${escJson(s)}\""
