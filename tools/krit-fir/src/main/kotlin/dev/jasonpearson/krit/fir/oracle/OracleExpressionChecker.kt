package dev.jasonpearson.krit.fir.oracle

import org.jetbrains.kotlin.diagnostics.DiagnosticReporter
import org.jetbrains.kotlin.fir.analysis.checkers.MppCheckerKind
import org.jetbrains.kotlin.fir.analysis.checkers.context.CheckerContext
import org.jetbrains.kotlin.fir.analysis.checkers.expression.FirFunctionCallChecker
import org.jetbrains.kotlin.fir.declarations.FirDeclarationOrigin
import org.jetbrains.kotlin.fir.declarations.utils.isSuspend
import org.jetbrains.kotlin.fir.expressions.FirFunctionCall
import org.jetbrains.kotlin.fir.references.toResolvedCallableSymbol
import org.jetbrains.kotlin.fir.expressions.FirAnonymousFunctionExpression
import org.jetbrains.kotlin.fir.symbols.SymbolInternals
import org.jetbrains.kotlin.fir.types.ConeClassLikeType
import org.jetbrains.kotlin.fir.types.FirResolvedTypeRef
import org.jetbrains.kotlin.fir.types.isMarkedNullable
import org.jetbrains.kotlin.fir.types.resolvedType

/**
 * FIR `FirFunctionCallChecker` that projects each visited
 * [FirFunctionCall] into an [ExpressionPayload] and pushes it onto the
 * active [OracleCollector], if any. Only callable resolution is exposed (no expression type
 * or nullability), since the Go-side rules consuming this data only
 * read `callTarget`, `callTargetSuspend`, and annotations.
 *
 * The checker gates itself on `OracleCollectorRegistry.current() != null`
 * so plugin-only compilations (the diagnostic `check()` command) pay
 * only a thread-local probe per call.
 */
internal object OracleExpressionChecker : FirFunctionCallChecker(MppCheckerKind.Common) {

    @OptIn(SymbolInternals::class)
    context(context: CheckerContext, reporter: DiagnosticReporter)
    override fun check(expression: FirFunctionCall) {
        val collector = OracleCollectorRegistry.current() ?: return
        val source = expression.source ?: return
        val filePath = context.containingFileSymbol?.fir?.sourceFile?.path ?: return
        val offsets = collector.offsetsFor(filePath) ?: return

        val startOffset = source.startOffset
        val endOffset = source.endOffset
        val (line, col) = offsets.lineColAt(startOffset)
        val key = "$line:$col"
        val startByte = offsets.byteOffsetAt(startOffset)
        val endByte = offsets.byteOffsetAt(endOffset)
        if (collector.hasExpressionRange(filePath, key, startByte, endByte)) return

        // A callee looked up on an error-typed receiver is the compiler's guess, so report it as unresolved: Go rules then
        // fall back to the call's name instead of trusting a declaration the program may not call.
        val viaError = ErrorInvolvement.calleeResolvedThroughError(expression)
        val callee = expression.calleeReference.toResolvedCallableSymbol()?.takeUnless { viaError }
        val lexicalFallback = expression.calleeReference.name.asString()

        var callTarget: String = lexicalFallback
        var callTargetResolved = false
        var callTargetSuspend = false
        var callTargetSignature: String? = null
        var annotations: List<String> = emptyList()
        if (callee != null) {
            val fqn = callee.callableId?.asSingleFqName()?.asString().orEmpty()
            if (fqn.isNotEmpty()) {
                callTarget = fqn
                callTargetResolved = true
                callTargetSuspend = callee.isSuspend
                callTargetSignature = topLevelSignature(callee)
                annotations = calleeAnnotationFqns(callee, context.session)
                // A slice reads the module's other files as class files, which drop SOURCE-retention annotations:
                // report the callee's source-side list instead (#740).
                if (callee.origin != FirDeclarationOrigin.Source) {
                    val declared = collector.binaryCalleeAnnotations?.let { lookup -> calleeSignature(callee)?.let(lookup) }
                    if (declared === AMBIGUOUS_ANNOTATIONS) collector.binaryCalleeAmbiguous = true
                    else if (declared != null) annotations = declared
                }
            }
        }

        if (callTarget.isEmpty()) return

        // The call's `resolvedType` is the type the rule sees through
        // `Resolver.expressionType(call)`. We render it in classId-FQN
        // format so rule jars see stable, fully qualified strings. Pre-2.6 the oracle pass left this empty because no
        // Go-side rule consumed it; now the FIR-backed Resolver does.
        val resolvedType = runCatching { expression.resolvedType }.getOrNull()
        // The Go side reads a leading "<error>" as an unknown type, which is what a guessed callee's type is.
        val typeFqn = if (viaError) "<error>" else resolvedType?.renderFqn().orEmpty()
        val typeNullable = !viaError && resolvedType?.isMarkedNullable == true
        val payload = ExpressionPayload(
            type = typeFqn,
            nullable = typeNullable,
            startByte = startByte,
            endByte = endByte,
            callTarget = callTarget,
            callTargetResolved = callTargetResolved,
            callTargetSuspend = callTargetSuspend,
            annotations = annotations,
            callTargetSignature = callTargetSignature,
        )
        collector.addCallExpression(filePath, key, payload)
        recordLambdaSuspendArguments(collector, filePath, offsets, expression, callee)
    }

    /**
     * Inspect the argument list and, for each lambda passed positionally,
     * record whether the matching value parameter declares a suspend
     * functional type. Answers "is this lambda passed to a
     * `suspend (...) -> R` parameter" at the call site, where FIR's resolved argument mapping carries
     * accurate parameter types — checking the lambda's own
     * `FirAnonymousFunction.status.isSuspend` doesn't work because FIR
     * doesn't propagate the suspend conversion onto the lambda
     * declaration in 2.3.21.
     *
     * Non-call-site lambdas (e.g. `val f: suspend () -> Unit = { ... }`)
     * aren't visited here; the resolver's "missing key → false" default
     * keeps the "unresolved → conservative false" contract.
     */
    @OptIn(SymbolInternals::class)
    private fun recordLambdaSuspendArguments(
        collector: OracleCollector,
        filePath: String,
        offsets: FileOffsetTable,
        call: FirFunctionCall,
        callee: org.jetbrains.kotlin.fir.symbols.impl.FirCallableSymbol<*>?,
    ) {
        if (callee !is org.jetbrains.kotlin.fir.symbols.impl.FirNamedFunctionSymbol) return
        val paramTypes = callee.fir.valueParameters
        val args = call.argumentList.arguments
        // Walk argument-position-for-position. Lambdas appear as
        // FirAnonymousFunctionExpression — wrappers around the lambda's
        // FirAnonymousFunction declaration. Matching by index is
        // approximate (named args + defaults can shift positions), but
        // works for the dominant block-builder shape rules care about.
        val n = minOf(args.size, paramTypes.size)
        for (i in 0 until n) {
            val arg = args[i] as? FirAnonymousFunctionExpression ?: continue
            val lambdaSource = arg.anonymousFunction.source ?: continue
            val (line, col) = offsets.lineColAt(lambdaSource.startOffset)
            val paramTypeRef = paramTypes[i].returnTypeRef as? FirResolvedTypeRef ?: continue
            val paramCone = paramTypeRef.coneType as? ConeClassLikeType ?: continue
            val classId = paramCone.lookupTag.classId.asFqNameString()
            val isSuspendFunctional = classId.startsWith("kotlin.coroutines.SuspendFunction") ||
                classId.startsWith("kotlin.coroutines.KSuspendFunction")
            collector.addLambdaSuspend(filePath, "$line:$col", isSuspendFunctional)
        }
    }
}
