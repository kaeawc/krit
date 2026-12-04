@file:OptIn(org.jetbrains.kotlin.compiler.plugin.ExperimentalCompilerApi::class, org.jetbrains.kotlin.config.CompilerConfiguration.Internals::class, org.jetbrains.kotlin.config.MessageCollectorAccess::class)
@file:Suppress("DEPRECATION", "DEPRECATION_ERROR")

package dev.jasonpearson.krit.fir.incremental

import dev.jasonpearson.krit.fir.isIsolatable
import org.jetbrains.kotlin.backend.common.CompilationException
import org.jetbrains.kotlin.backend.common.actualizer.IrExtraActualDeclarationExtractor
import org.jetbrains.kotlin.backend.common.extensions.IrGenerationExtension
import org.jetbrains.kotlin.backend.common.phaser.then
import org.jetbrains.kotlin.backend.jvm.JvmIrSpecialAnnotationSymbolProvider
import org.jetbrains.kotlin.backend.jvm.JvmIrTypeSystemContext
import org.jetbrains.kotlin.builtins.DefaultBuiltIns
import org.jetbrains.kotlin.cli.pipeline.jvm.JvmBackendPipelineArtifact
import org.jetbrains.kotlin.compiler.plugin.getCompilerExtensions
import org.jetbrains.kotlin.config.AnalysisFlags
import org.jetbrains.kotlin.config.languageVersionSettings
import org.jetbrains.kotlin.fir.backend.Fir2IrComponents
import org.jetbrains.kotlin.fir.declarations.FirFile
import org.jetbrains.kotlin.fir.backend.Fir2IrConfiguration
import org.jetbrains.kotlin.fir.backend.jvm.FirDirectJavaActualDeclarationExtractor
import org.jetbrains.kotlin.fir.backend.jvm.FirJvmVisibilityConverter
import org.jetbrains.kotlin.fir.backend.jvm.JvmFir2IrExtensions
import org.jetbrains.kotlin.fir.pipeline.convertToIrAndActualize
import org.jetbrains.kotlin.ir.backend.jvm.serialization.JvmIrMangler
import org.jetbrains.kotlin.util.FileAnalysisException
import org.jetbrains.kotlin.util.SourceCodeAnalysisException
import org.jetbrains.kotlin.KtSourceElement
import org.jetbrains.kotlin.cli.common.ExitCode
import org.jetbrains.kotlin.cli.common.arguments.K2JVMCompilerArguments
import org.jetbrains.kotlin.cli.common.diagnosticsCollector
import org.jetbrains.kotlin.cli.common.fir.FirDiagnosticsCompilerResultsReporter
import org.jetbrains.kotlin.config.CompilerConfiguration
import org.jetbrains.kotlin.config.messageCollector
import org.jetbrains.kotlin.cli.common.messages.CompilerMessageSeverity
import org.jetbrains.kotlin.cli.common.messages.CompilerMessageSourceLocation
import org.jetbrains.kotlin.cli.common.messages.GroupingMessageCollector
import org.jetbrains.kotlin.cli.common.messages.MessageCollector
import org.jetbrains.kotlin.cli.pipeline.AbstractCliPipeline
import org.jetbrains.kotlin.cli.pipeline.CheckCompilationErrors
import org.jetbrains.kotlin.cli.pipeline.ArgumentsPipelineArtifact
import org.jetbrains.kotlin.cli.pipeline.ConfigurationPipelineArtifact
import org.jetbrains.kotlin.cli.pipeline.PipelineContext
import org.jetbrains.kotlin.cli.pipeline.PipelinePhase
import org.jetbrains.kotlin.cli.pipeline.jvm.JvmBackendPipelinePhase
import org.jetbrains.kotlin.cli.pipeline.jvm.JvmConfigurationPipelinePhase
import org.jetbrains.kotlin.cli.pipeline.jvm.JvmFir2IrPipelinePhase
import org.jetbrains.kotlin.cli.pipeline.jvm.JvmFrontendPipelineArtifact
import org.jetbrains.kotlin.cli.pipeline.jvm.JvmFrontendPipelinePhase
import org.jetbrains.kotlin.cli.pipeline.jvm.JvmWriteOutputsPhase
import org.jetbrains.kotlin.config.Services
import org.jetbrains.kotlin.diagnostics.Severity
import org.jetbrains.kotlin.diagnostics.impl.DiagnosticsCollectorImpl
import org.jetbrains.kotlin.fir.pipeline.AllModulesFrontendOutput
import org.jetbrains.kotlin.cli.pipeline.jvm.JvmFir2IrPipelineArtifact
import org.jetbrains.kotlin.ir.declarations.IrAnonymousInitializer
import org.jetbrains.kotlin.ir.IrElement
import org.jetbrains.kotlin.ir.declarations.IrClass
import org.jetbrains.kotlin.ir.IrStatement
import org.jetbrains.kotlin.ir.expressions.IrExpression
import org.jetbrains.kotlin.ir.expressions.impl.IrBlockImpl
import org.jetbrains.kotlin.ir.visitors.IrElementTransformerVoid
import org.jetbrains.kotlin.ir.visitors.IrVisitorVoid
import org.jetbrains.kotlin.ir.visitors.transformChildrenVoid
import org.jetbrains.kotlin.ir.visitors.acceptChildrenVoid
import org.jetbrains.kotlin.ir.declarations.IrConstructor
import org.jetbrains.kotlin.ir.declarations.IrParameterKind
import org.jetbrains.kotlin.ir.declarations.IrDeclaration
import org.jetbrains.kotlin.ir.declarations.IrEnumEntry
import org.jetbrains.kotlin.ir.declarations.IrField
import org.jetbrains.kotlin.ir.declarations.IrFunction
import org.jetbrains.kotlin.ir.declarations.IrProperty
import org.jetbrains.kotlin.ir.expressions.IrBlock
import org.jetbrains.kotlin.ir.expressions.IrBlockBody
import org.jetbrains.kotlin.ir.expressions.IrStatementOrigin
import org.jetbrains.kotlin.ir.expressions.IrDelegatingConstructorCall
import org.jetbrains.kotlin.ir.expressions.IrEnumConstructorCall
import org.jetbrains.kotlin.ir.expressions.IrInstanceInitializerCall
import org.jetbrains.kotlin.ir.expressions.IrMemberAccessExpression
import org.jetbrains.kotlin.ir.expressions.impl.IrConstImpl
import org.jetbrains.kotlin.ir.expressions.impl.IrThrowImpl
import org.jetbrains.kotlin.config.phaser.CompilerPhase
import org.jetbrains.kotlin.platform.jvm.JvmPlatforms
import org.jetbrains.kotlin.util.PerformanceManager
import org.jetbrains.kotlin.util.PerformanceManagerImpl
import java.util.concurrent.ConcurrentLinkedQueue

/**
 * The stock JVM frontend without its error check: the compile goes on to [BackendPhase] even when the frontend
 * reported compiler errors, which decides whether the backend runs.
 */
private object ToleratingFrontendPhase :
    PipelinePhase<ConfigurationPipelineArtifact, JvmFrontendPipelineArtifact>(name = "KritFrontend") {
    override fun executePhase(input: ConfigurationPipelineArtifact): JvmFrontendPipelineArtifact? =
        JvmFrontendPipelinePhase.executePhase(input)
}

/**
 * The stock JVM fir2ir ([JvmFir2IrPipelinePhase]), with the Fir2Ir configuration the Analysis API uses
 * ([Fir2IrConfiguration.forAnalysisApi]) when [partial] says files were left out, else the JVM compile's.
 *
 * The two differ in `allowNonCachedDeclarations`, and in `skipBodies`, which only the JVM one reads from
 * `SKIP_BODIES`; nothing sets that key. A snapshot that leaves files out of the backend still has the rest of the
 * module refer to their source declarations, which the JVM configuration does not expect: a clean file that calls
 * `hashCode`, `equals` or `toString` of a data class, data object or value class declared in a left-out file fails
 * its check that only `componentN` and `copy` are cached that way (#2152). With the flag, fir2ir binds those
 * references (`fillUnboundSymbols`) and keeps the FIR bodies it converted (no `FirDeclarationsContentCleaner`), so a
 * retry can convert the same FIR again. A whole module takes the JVM configuration, whose cleaner frees each FIR body
 * once it is converted, so the FIR does not stay in memory through the backend.
 */
private fun convertToIr(input: JvmFrontendPipelineArtifact, partial: Boolean): JvmFir2IrPipelineArtifact {
    val configuration = input.configuration
    val fir2IrConfiguration = if (partial) {
        Fir2IrConfiguration.forAnalysisApi(
            configuration, configuration.languageVersionSettings, configuration.diagnosticsCollector,
        )
    } else {
        Fir2IrConfiguration.forJvmCompilation(configuration, configuration.diagnosticsCollector)
    }
    IncrementalTestHook.onFir2Ir?.invoke(fir2IrConfiguration.allowNonCachedDeclarations)
    val stdlib = configuration.languageVersionSettings.getFlag(AnalysisFlags.stdlibCompilation)
    val extractors: (Fir2IrComponents) -> List<IrExtraActualDeclarationExtractor> = if (stdlib) {
        { _ -> emptyList() }
    } else {
        { components -> listOfNotNull(FirDirectJavaActualDeclarationExtractor.initializeIfNeeded(components)) }
    }
    val result = input.frontendOutput.convertToIrAndActualize(
        JvmFir2IrExtensions(),
        fir2IrConfiguration,
        configuration.getCompilerExtensions(IrGenerationExtension),
        JvmIrMangler,
        FirJvmVisibilityConverter,
        DefaultBuiltIns.Instance,
        ::JvmIrTypeSystemContext,
        JvmIrSpecialAnnotationSymbolProvider,
        extractors,
    )
    // The main class only names a jar's entry point; a snapshot is a directory.
    return JvmFir2IrPipelineArtifact(
        result, configuration, input.environment, input.sourceFiles, mainClassFqName = null,
    )
}

private fun count(files: Int) = "$files file${if (files == 1) "" else "s"}"

/** At most this many backend runs leave out one more file each after a crash in a file (#2152). */
internal const val MAX_BACKEND_RETRIES = 3

// The two messages of FileAnalysisException, which has no getter for its path: with and without a position.
private val ANALYSING = Regex("""^(?:While analysing (.+?):\d+:\d+|Somewhere in file (.+?)): """)

/**
 * The source file a backend crash names (canonical path), from the first exception in [t]'s causes that names one.
 * A `SourceCodeAnalysisException` names only a source element, which [fileOf] maps to its file.
 */
internal fun crashedFile(t: Throwable, fileOf: (KtSourceElement) -> String? = { null }): String? {
    val seen = HashSet<Throwable>()
    var cause: Throwable? = t
    while (cause != null && seen.add(cause)) {
        val path = when (cause) {
            is CompilationException -> cause.path
            is FileAnalysisException -> cause.message?.let { m -> ANALYSING.find(m)?.groupValues?.drop(1)?.firstOrNull { it.isNotEmpty() } }
            is SourceCodeAnalysisException -> fileOf(cause.source)
            else -> null
        }
        if (!path.isNullOrEmpty()) return canonicalPath(path)
        cause = cause.cause
    }
    return null
}

/**
 * Runs fir2ir and the backend on the frontend's output, or ends the pipeline: [onDone] gets the compilation's
 * configuration and returns the files to leave out of the backend (canonical paths), or null when the backend must
 * not run. Files left out lose their FIR for the backend, and the backend gets a fresh diagnostics collector and
 * the message collector [backendMessages] wraps around the compile's, so the frontend's errors in those files
 * neither reach its output nor stop it.
 *
 * A compiled file with an error type in a declaration ([errorTypedFiles]) is left out before the first run: its
 * metadata cannot be serialized (#2205).
 *
 * In a run that left files out, a crash that names one of the compiled files leaves that file out too and runs
 * again, at most [MAX_BACKEND_RETRIES] times and while the files left out stay within [maxLeftOut]; [onLeftOut] hears
 * each new set. A crash that names no file, such as a compiler plugin's IR generation extension that cannot find a
 * declaration it generated for a class in a left-out file, leaves out once every compiled file that refers to a
 * left-out file, by the frontend's [lookups] and by class supertypes and annotation class arguments
 * ([referenceClosure]). The IR extensions keep running: they can write metadata that slices read. Past that, the
 * crash ends the compile as before, and [isolation] says what was left out and why the retries stopped. A crash in
 * a run of the whole module is not retried: its fir2ir freed the FIR bodies it converted, so they cannot be converted
 * again. Bodies are stripped ([StripBodiesPhase]) whenever a file is left out.
 *
 * Codegen errors that are diagnostics, not crashes (a JVM signature clash), end the pipeline as the stock backend
 * phase's post-action does: [onBackendErrors] hears them, after they reach the run's message collector.
 * [emitting] counts the files of the last backend run that declare something, which must each write a class file.
 */
private class BackendPhase(
    private val onDone: (CompilerConfiguration) -> Set<String>?,
    private val backendMessages: (MessageCollector) -> MessageCollector,
    private val maxLeftOut: Int,
    private val lookups: Map<String, Set<Sym>>?,
    private val onLeftOut: (Set<String>) -> Unit,
    private val onBackendErrors: () -> Unit,
) : PipelinePhase<JvmFrontendPipelineArtifact, JvmBackendPipelineArtifact>(name = "KritBackend") {
    @Volatile var emitting = 0
        private set

    /**
     * What the files left out were and why the last run's crash ended the retries, when it did in a run that left
     * files out; null otherwise. The snapshot's failure reason starts with it.
     */
    @Volatile var isolation: String? = null
        private set

    // A backend crash is not a closed set of types; isIsolatable rethrows what must not be caught.
    @Suppress("TooGenericExceptionCaught")
    override fun executePhase(input: JvmFrontendPipelineArtifact): JvmBackendPipelineArtifact? {
        val files = input.frontendOutput.outputs.flatMap { it.fir }
        val errored = onDone(input.configuration) ?: return null
        var leftOut = withErrorTyped(files, errored)
        val retry = Retry(files, errored.size, leftOut.size - errored.size)
        while (true) {
            val artifact = without(input, leftOut)
            val partial = leftOut.isNotEmpty()
            try {
                return backend(convertToIr(artifact, partial), partial)
            } catch (t: Throwable) {
                if (!isIsolatable(t) || !partial) throw t
                leftOut = retry.next(t, leftOut)
                onLeftOut(leftOut)
            }
        }
    }

    /** The files a run after a crash leaves out, or the crash rethrown once [isolation] says why it is not retried. */
    private inner class Retry(private val firFiles: List<FirFile>, private val errored: Int, private val typed: Int) {
        private val compiled = firFiles.mapNotNullTo(HashSet()) { file -> file.sourceFile?.path?.let(::canonicalPath) }
        private val fileOf = sourceFileResolver(firFiles)
        private var retries = 0
        private var named = 0
        private var closure: String? = null

        private fun giveUp(t: Throwable, why: String): Nothing {
            val done = "left out ${count(errored)} with errors, $typed with error types and $named after crashes"
            isolation = listOfNotNull(done, closure, why).joinToString("; ")
            throw t
        }

        fun next(t: Throwable, leftOut: Set<String>): Set<String> {
            if (retries >= MAX_BACKEND_RETRIES) giveUp(t, "$retries retries, the most a snapshot runs")
            retries++
            val file = crashedFile(t, fileOf)?.takeIf { it in compiled && it !in leftOut }
            if (file != null) {
                if (leftOut.size + 1 > maxLeftOut) {
                    giveUp(t, "leaving out the crashed file would exceed maxLeftOut=$maxLeftOut")
                }
                named++
                return leftOut + file
            }
            if (closure != null) giveUp(t, "the closure retry crashed again")
            val all = referenceClosure(firFiles, leftOut, lookups.orEmpty())
            val more = all.size - leftOut.size
            if (more == 0) giveUp(t, "closure retry not run: no compiled file refers to a left-out file")
            if (all.size > maxLeftOut) {
                giveUp(t, "closure retry not run: ${count(more)} more would exceed maxLeftOut=$maxLeftOut")
            }
            closure = "closure retry left out ${count(more)} more"
            return all
        }
    }

    /** [leftOut] plus the [errorTypedFiles] of [files]; past [maxLeftOut] the backend does not run. */
    private fun withErrorTyped(files: List<FirFile>, leftOut: Set<String>): Set<String> {
        val errorTyped = errorTypedFiles(files, leftOut)
        if (errorTyped.isEmpty()) return leftOut
        val all = leftOut + errorTyped
        check(all.size <= maxLeftOut) {
            "${errorTyped.size} files have an error type in a declaration; ${all.size} files would be left out"
        }
        onLeftOut(all)
        return all
    }

    /** The stock backend phase on [ir], with its pre-check and its post-action; null when either finds errors. */
    private fun backend(ir: JvmFir2IrPipelineArtifact, partial: Boolean): JvmBackendPipelineArtifact? {
        val files = ir.result.irModuleFragment.files
        IncrementalTestHook.onBackendFiles?.invoke(files.map { it.fileEntry.name })
        // The check the stock backend phase runs before it starts.
        val configuration = ir.configuration
        if (configuration.diagnosticsCollector.hasErrors || configuration.messageCollector.hasErrors()) {
            FirDiagnosticsCompilerResultsReporter.reportToMessageCollector(
                configuration.diagnosticsCollector, configuration,
            )
            return null
        }
        emitting = files.count { file ->
            file.declarations.any { it is IrClass || it is IrFunction || it is IrProperty }
        }
        val output = JvmBackendPipelinePhase.executePhase(StripBodiesPhase { partial }.executePhase(ir))
        // The stock phase's post-action, which a direct call skips: codegen's diagnostics end the pipeline.
        val check = CheckCompilationErrors.CheckDiagnosticCollector
        if (!check.checkHasErrorsAndReportToMessageCollector(output.configuration)) return output
        onBackendErrors()
        return null
    }

    private fun without(input: JvmFrontendPipelineArtifact, leftOut: Set<String>): JvmFrontendPipelineArtifact {
        if (leftOut.isEmpty()) return input
        val configuration = input.configuration.copy()
        configuration.diagnosticsCollector = DiagnosticsCollectorImpl()
        configuration.messageCollector = backendMessages(input.configuration.messageCollector)
        val output = input.frontendOutput.outputs.map { module ->
            module.copy(fir = module.fir.filter { file -> file.sourceFile?.path?.let(::canonicalPath) !in leftOut })
        }
        return input.copy(frontendOutput = AllModulesFrontendOutput(output), configuration = configuration)
    }
}

/**
 * Replaces every function body, field initializer, default value and enum entry argument of the compile's IR
 * with `throw null` (or nothing) when [enabled] says so, which is when files were left out of the backend (#971): code that calls into a
 * left-out file (its top-level functions, its inline functions) cannot be generated without that file. A slice reads
 * the snapshot through the frontend only, which never looks at bytecode bodies: the Kotlin metadata, the signatures
 * and the constants (const initializers stay) are what it reads, and those come out of the backend unchanged. A
 * local class or anonymous object stays where it is declared, since its name can be part of a signature (an anonymous
 * object's type) and is given while its body is lowered: around it every call is stripped, and its members too.
 */
private class StripBodiesPhase(private val enabled: () -> Boolean) :
    PipelinePhase<JvmFir2IrPipelineArtifact, JvmFir2IrPipelineArtifact>(name = "KritStripBodies") {
    override fun executePhase(input: JvmFir2IrPipelineArtifact): JvmFir2IrPipelineArtifact {
        if (!enabled()) return input
        val builtIns = input.result.irBuiltIns
        val factory = builtIns.irFactory
        fun throwNull(start: Int, end: Int) =
            IrThrowImpl(start, end, builtIns.nothingType, IrConstImpl.constNull(start, end, builtIns.nothingNType))
        fun declaresLocalClass(element: IrElement): Boolean {
            var found = false
            element.acceptChildrenVoid(object : IrVisitorVoid() {
                override fun visitElement(element: IrElement) { if (!found) element.acceptChildrenVoid(this) }
                override fun visitClass(declaration: IrClass) { found = true }
            })
            return found
        }
        // An argument that holds a local class keeps it, through [aroundClasses]; the others become `throw null`.
        fun stripArguments(call: IrMemberAccessExpression<*>, aroundClasses: ((IrExpression) -> IrExpression)?) {
            // The dispatch receiver of an inner class's call stays: it is the outer instance, not user code.
            for (i in call.arguments.indices) {
                val parameter = call.symbol.owner.let { (it as? IrFunction)?.parameters?.getOrNull(i) }
                if (parameter?.kind == IrParameterKind.DispatchReceiver) continue
                val argument = call.arguments[i] ?: continue
                call.arguments[i] = if (aroundClasses != null && declaresLocalClass(argument)) aroundClasses(argument)
                else throwNull(argument.startOffset, argument.endOffset)
            }
        }
        lateinit var stripClass: (IrClass) -> Unit
        // Strips the code around the local classes of [element]: each class is stripped like any class, and every
        // call is replaced by `throw null`, after the arguments that hold a local class, which stay.
        fun stripAroundLocalClasses(element: IrElement) {
            if (element is IrClass) { stripClass(element); return }
            val transformer = object : IrElementTransformerVoid() {
                override fun visitClass(declaration: IrClass): IrStatement { stripClass(declaration); return declaration }
                // An object expression is the object's class and the call of its constructor, which lowerings expect.
                override fun visitBlock(expression: IrBlock): IrExpression {
                    if (expression.origin != IrStatementOrigin.OBJECT_LITERAL) return super.visitBlock(expression)
                    for (statement in expression.statements) {
                        when (statement) {
                            is IrClass -> stripClass(statement)
                            is IrMemberAccessExpression<*> -> stripArguments(statement) { it.transform(this, null) as IrExpression }
                        }
                    }
                    return expression
                }
                override fun visitMemberAccess(expression: IrMemberAccessExpression<*>): IrExpression {
                    val start = expression.startOffset
                    val end = expression.endOffset
                    // A constructor's delegating call stays (lowerings rewrite it); its arguments are stripped.
                    if (expression is IrDelegatingConstructorCall || expression is IrEnumConstructorCall) {
                        stripArguments(expression) { it.transform(this, null) as IrExpression }
                        return expression
                    }
                    if (!declaresLocalClass(expression)) return throwNull(start, end)
                    val kept = expression.arguments.filterNotNull().filter(::declaresLocalClass).map { it.transform(this, null) as IrExpression }
                    return IrBlockImpl(start, end, builtIns.nothingType, null, kept + throwNull(start, end))
                }
            }
            // The element itself goes through the transformer too when it can (an object expression), else its children.
            if (element is IrExpression) element.transform(transformer, null) else element.transformChildrenVoid(transformer)
        }
        fun strip(declaration: IrDeclaration) {
            when (declaration) {
                is IrClass -> declaration.declarations.toList().forEach(::strip)
                is IrProperty -> {
                    declaration.getter?.let(::strip); declaration.setter?.let(::strip); declaration.backingField?.let(::strip)
                }
                is IrField -> if (declaration.correspondingPropertySymbol?.owner?.isConst != true) {
                    val initializer = declaration.initializer
                    if (initializer != null && declaresLocalClass(initializer)) stripAroundLocalClasses(initializer)
                    else declaration.initializer = null
                }
                is IrEnumEntry -> {
                    // The entry's constructor call stays (the enum lowering needs it); its arguments go.
                    declaration.initializerExpression?.let { init ->
                        if (declaresLocalClass(init)) stripAroundLocalClasses(init)
                        else (init.expression as? IrMemberAccessExpression<*>)?.let { stripArguments(it, null) }
                    }
                    declaration.correspondingClass?.let(::strip)
                }
                is IrAnonymousInitializer -> if (declaresLocalClass(declaration.body)) stripAroundLocalClasses(declaration.body) else declaration.body = factory.createBlockBody(declaration.startOffset, declaration.endOffset)
                is IrFunction -> {
                    for (parameter in declaration.parameters) parameter.defaultValue?.let { default ->
                        if (declaresLocalClass(default)) { stripAroundLocalClasses(default); return@let }
                        parameter.defaultValue = factory.createExpressionBody(default.startOffset, default.endOffset, throwNull(default.startOffset, default.endOffset))
                    }
                    val body = declaration.body ?: return
                    if (declaresLocalClass(body)) { stripAroundLocalClasses(body); return }
                    // A constructor keeps its delegating call (lowerings such as the inner-class one rewrite it),
                    // with its arguments stripped, and the instance initializer call; nothing else.
                    val kept = if (declaration is IrConstructor) (body as? IrBlockBody)?.statements.orEmpty().filter {
                        it is IrDelegatingConstructorCall || it is IrInstanceInitializerCall
                    } else emptyList()
                    for (call in kept) if (call is IrDelegatingConstructorCall) stripArguments(call, null)
                    declaration.body = factory.createBlockBody(body.startOffset, body.endOffset).apply {
                        statements += kept.ifEmpty { listOf(throwNull(body.startOffset, body.endOffset)) }
                    }
                }
                else -> {}
            }
        }
        stripClass = { strip(it) }
        for (file in input.result.irModuleFragment.files) file.declarations.toList().forEach(::strip)
        return input
    }
}

/**
 * The stock K2 JVM phases (configuration, frontend, fir2ir, backend, output), with a marker after the frontend
 * ([BackendPhase], which also runs fir2ir and the backend).
 * The frontend is the same phase [dev.jasonpearson.krit.fir.runner.FrontendOnlyJvmPipeline] runs, so everything up
 * to the marker reports exactly what a frontend-only check reports.
 *
 * Two phases of the compiler's own JVM chain are left out. `FrontendFilesForPluginsGenerationPipelinePhase` lets
 * compiler plugins generate source files for the frontend; krit's plugin generates none, and the frontend-only
 * pipeline that is today's check does not run it either. `JvmSerializeCommonMetadataPipelinePhase` writes common
 * metadata for multiplatform compilations, which never get a snapshot (`expect`/`actual` falls back).
 */
private class SnapshotJvmPipeline(private val backend: BackendPhase) : AbstractCliPipeline<K2JVMCompilerArguments>() {
    override val defaultPerformanceManager: PerformanceManager =
        PerformanceManagerImpl(JvmPlatforms.defaultJvmPlatform, "Kotlin to JVM Compiler (snapshot)")

    override fun createCompoundPhase(
        arguments: K2JVMCompilerArguments,
    ): CompilerPhase<PipelineContext, ArgumentsPipelineArtifact<K2JVMCompilerArguments>, *> =
        JvmConfigurationPipelinePhase then ToleratingFrontendPhase then backend then JvmWriteOutputsPhase
}

/**
 * One whole-module check compile that also writes the module's binary snapshot: the stock phases with the backend,
 * `-Xreport-output-files`, into [snapshot]'s directory.
 *
 * It is a check first. The messages and the lookup recording see the frontend exactly as in a frontend-only compile
 * and nothing after it: once the frontend is done, [run] hands over every message the frontend produced, then drops
 * every later one (a backend diagnostic must not turn a clean verdict into an error) and freezes the lookups. The
 * compile's verdicts are therefore the verdicts of a frontend-only check, whatever the backend does. A backend
 * failure after the frontend only costs the snapshot.
 *
 * A module whose compiler errors all sit in files (#971) still gets a snapshot, of its other files: the files with
 * an error are left out of the backend ([leftOut]), so they have no binary and every slice compiles them from source.
 * When the backend of such a run crashes in a compiled file, that file is left out too and the backend runs again
 * (#2152); it has no compiler error, only no binary.
 * The backend only writes the class files a slice reads for their metadata; a clean file that refers to a left-out
 * file's declaration compiles to a reference by name, which is all a slice needs. No snapshot is built when more than
 * [maxLeftOut] files have an error (slices that carry that many files cost what a full check costs), or when the
 * compile has an error not tied to a file.
 *
 * The compiler keeps the frontend's diagnostics (every krit finding is a warning) in its diagnostics collector and
 * hands them to the message collector only when the pipeline ends, which here is after the backend. The marker
 * therefore reports and flushes them itself, before the backend runs; the end-of-pipeline repeat is dropped.
 */
internal class SnapshotBuild(
    val snapshot: Snapshot, private val lookups: CompileLookups?, private val maxLeftOut: Int = 0,
) {
    private val outputMessages = ConcurrentLinkedQueue<String>()

    /** The frontend finished without a compiler error outside [leftOut], so the backend ran (or failed trying). */
    @Volatile var frontendClean = false
        private set

    /**
     * Why the frontend's errors kept the backend from running, over every compiled file (not only the requested
     * ones): an error not tied to a file, or more files with an error than [maxLeftOut]. Null when it ran, or did not
     * get as far.
     */
    @Volatile var declined: String? = null
        private set

    /**
     * The files the backend left out, canonical paths: the files with a compiler error, plus any a backend crash
     * named in a retry. They have no binary in [snapshot].
     */
    @Volatile var leftOut: Set<String> = emptySet()
        private set

    /** Why the backend run failed after the frontend; null when it did not. */
    @Volatile var failure: Throwable? = null
        private set

    /** True when [snapshot] now holds the class files of the module's files outside [leftOut]. */
    @Volatile var built = false
        private set

    // Messages pass through until the frontend's are delivered; after that they are the backend's and are dropped.
    @Volatile private var dropping = false

    fun run(args: K2JVMCompilerArguments, services: Services, messages: MessageCollector): ExitCode {
        // The backend's first error, for the failure: it reaches either collector (a crash goes to the compile's).
        var backendError: String? = null
        fun noteBackend(severity: CompilerMessageSeverity, message: String) {
            if (severity.isError && backendError == null) backendError = message.lineSequence().take(3).joinToString(" ")
        }
        val gate = object : MessageCollector {
            override fun clear() = messages.clear()
            override fun hasErrors() = messages.hasErrors()
            override fun report(severity: CompilerMessageSeverity, message: String, location: CompilerMessageSourceLocation?) {
                if (severity == CompilerMessageSeverity.OUTPUT) { outputMessages += message; return }
                if (!dropping) messages.report(severity, message, location) else noteBackend(severity, message)
            }
        }
        var frontendErrors = false
        // The backend's own errors, once files were left out: the compile's collector already holds the frontend's.
        var backendErrors = false
        val backendMessages = { compile: MessageCollector ->
            object : MessageCollector {
                override fun clear() = compile.clear()
                override fun hasErrors() = backendErrors
                override fun report(severity: CompilerMessageSeverity, message: String, location: CompilerMessageSourceLocation?) {
                    if (severity.isError) backendErrors = true
                    noteBackend(severity, message)
                    compile.report(severity, message, location)
                }
            }
        }
        val onLeftOut = { files: Set<String> ->
            // A run that crashed left nothing: the next run's errors are its own.
            leftOut = files
            backendErrors = false
            backendError = null
        }
        val backend = BackendPhase(onDone = pipeline@{ configuration ->
            // The frontend's errors: in files, which the backend can leave out, or not tied to one, which it cannot.
            val diagnostics = configuration.diagnosticsCollector
            val byFile = diagnostics.diagnosticsByFile.entries.filter { (_, list) -> list.any { it.severity == Severity.ERROR } }
            val errored = byFile.mapTo(LinkedHashSet()) { (file, _) -> file?.path?.let(::canonicalPath) }
            frontendErrors = diagnostics.hasErrors || configuration.messageCollector.hasErrors()
            if (frontendErrors) {
                val inFiles = byFile.sumOf { (_, list) -> list.count { it.severity == Severity.ERROR } }
                val untied = null in errored || configuration.messageCollector.hasErrors() ||
                    diagnostics.diagnostics.count { it.severity == Severity.ERROR } > inFiles
                if (untied || errored.isEmpty() || errored.size > maxLeftOut) {
                    val files = errored.filterNotNull().size
                    val counted = "compile errors in $files file${if (files == 1) "" else "s"}"
                    declined = if (untied || files == 0) "a compiler error not tied to a file"
                        else "$counted, more than the $maxLeftOut a snapshot leaves out"
                    return@pipeline null
                }
            }
            // Without the buffer to flush the frontend's messages cannot be told from the backend's: fail closed,
            // no backend and no snapshot, instead of letting backend messages reach the verdict.
            val buffer = (configuration.messageCollector as? GroupingMessageCollector)
                ?.takeUnless { IncrementalTestHook.hideMessageBuffer }
            if (buffer == null) {
                failure = IllegalStateException("the compiler's message buffer is not available; no snapshot")
                return@pipeline null
            }
            frontendClean = true
            leftOut = if (frontendErrors) errored.filterNotNullTo(LinkedHashSet()) else emptySet()
            FirDiagnosticsCompilerResultsReporter.reportToMessageCollector(diagnostics, configuration)
            buffer.flush()
            dropping = true
            lookups?.freeze()
            IncrementalTestHook.onStage?.invoke(IncrementalStage.SNAPSHOT_BACKEND)
            leftOut
        }, backendMessages = backendMessages, maxLeftOut = maxLeftOut, lookups = lookups?.byFile, onLeftOut = onLeftOut,
            onBackendErrors = { backendErrors = true })
        val pipeline = SnapshotJvmPipeline(backend)
        val exit = try {
            pipeline.execute(args, services, gate)
        } catch (t: Throwable) {
            // Before the marker this is today's failure and propagates as before.
            if (!frontendClean || !isIsolatable(t)) throw t
            failure = t
            ExitCode.OK
        }
        if (!frontendClean) {
            // Ended at the marker without a backend: the frontend's messages went out normally at the end, and the
            // compile's exit code is the frontend's.
            if (frontendErrors && failure == null) return ExitCode.COMPILATION_ERROR
            return if (failure != null) ExitCode.OK else exit
        }
        // With files left out the compile ends in COMPILATION_ERROR for the frontend's errors; only the backend's count.
        val backendFailed = backendErrors ||
            if (leftOut.isEmpty()) exit != ExitCode.OK else exit == ExitCode.INTERNAL_ERROR
        if (failure == null && backendFailed) {
            failure = IllegalStateException("snapshot backend exited with $exit${backendError?.let { ": $it" }.orEmpty()}")
        }
        // A partial snapshot dropped after a crash says what isolation did, ahead of the crash itself.
        val isolation = backend.isolation
        failure?.takeIf { isolation != null }?.let { crash ->
            val first = crash.message?.lineSequence()?.firstOrNull().orEmpty()
            failure = IllegalStateException("$isolation: ${crash.javaClass.simpleName}: $first", crash)
        }
        if (failure == null) {
            try {
                val outputs = Snapshot.parseOutputs(outputMessages)
                // The output writer writes nothing after an error: a snapshot without its binaries is no snapshot.
                if (outputs.isEmpty() && backend.emitting > 0) {
                    failure = IllegalStateException(
                        "snapshot backend wrote no class files for ${backend.emitting} files",
                    )
                } else {
                    snapshot.adopt(outputs)
                    built = true
                }
            } catch (t: Throwable) {
                if (!isIsolatable(t)) throw t
                failure = t
            }
        }
        // As far as the check goes the compile ended with the frontend: an error there is the compile's.
        // A file left out only for a backend crash has no frontend error: the compile is clean.
        return if (frontendErrors) ExitCode.COMPILATION_ERROR else ExitCode.OK
    }
}
