package dev.jasonpearson.krit.fir.checkers.coroutines

import dev.jasonpearson.krit.fir.FirRule
import dev.jasonpearson.krit.fir.report
import dev.jasonpearson.krit.fir.support.classIdOf
import dev.jasonpearson.krit.fir.support.hasSuspendFunctionType
import dev.jasonpearson.krit.fir.support.runsInPlace
import dev.jasonpearson.krit.fir.support.unwrapArgument
import org.jetbrains.kotlin.KtRealSourceElementKind
import org.jetbrains.kotlin.diagnostics.DiagnosticReporter
import org.jetbrains.kotlin.fir.analysis.checkers.MppCheckerKind
import org.jetbrains.kotlin.fir.analysis.checkers.context.CheckerContext
import org.jetbrains.kotlin.fir.analysis.checkers.expression.ExpressionCheckers
import org.jetbrains.kotlin.fir.analysis.checkers.expression.FirFunctionCallChecker
import org.jetbrains.kotlin.fir.declarations.FirAnonymousFunction
import org.jetbrains.kotlin.fir.declarations.FirClass
import org.jetbrains.kotlin.fir.declarations.FirFunction
import org.jetbrains.kotlin.fir.declarations.FirNamedFunction
import org.jetbrains.kotlin.fir.declarations.FirProperty
import org.jetbrains.kotlin.fir.declarations.utils.isSuspend
import org.jetbrains.kotlin.fir.expressions.FirCallableReferenceAccess
import org.jetbrains.kotlin.fir.expressions.FirFunctionCall
import org.jetbrains.kotlin.fir.references.toResolvedCallableSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirCallableSymbol
import org.jetbrains.kotlin.fir.types.classId
import org.jetbrains.kotlin.fir.types.coneTypeOrNull
import org.jetbrains.kotlin.name.FqName
import org.jetbrains.kotlin.name.Name

// Flags java.lang.Thread.sleep inside a suspend function or a suspend lambda:
// it blocks the thread the coroutine runs on, where delay() suspends.
//
// Mirrors the Go SleepInsteadOfDelay rule, which matches the text `Thread.sleep`
// (or the qualified name) and then decides by call name whether an enclosing
// lambda runs as a coroutine (a fixed list of builders) or in the caller's
// context (a fixed list of inline stdlib functions). The checker resolves the
// callee to java.lang.Thread.sleep and reads the context from the compiler:
// the enclosing function is `suspend`, or the enclosing lambda has a suspend
// function type, looking outward through lambdas of inline calls and local
// variable initializers. A suspend function or lambda whose receiver is
// kotlinx.coroutines.test.TestScope (the runTest body) is not one: delay()
// there runs on virtual time. A crossinline lambda can run later outside the
// coroutine, so it is looked through only for suspendCoroutine and
// suspendCancellableCoroutine, which run it before they suspend. Like Go it
// also reports a `Thread::sleep` reference passed as a call argument, on the
// reference, and reports a call on the callee name `sleep`, where Go and
// detekt put it, so a chain split across lines keeps the finding on `.sleep`.
internal object SleepInsteadOfDelay : FirFunctionCallChecker(MppCheckerKind.Common), FirRule {
    override val ruleId = "SleepInsteadOfDelay"
    override val expressionCheckers = object : ExpressionCheckers() {
        override val functionCallCheckers = setOf(SleepInsteadOfDelay)
    }

    private const val MESSAGE = "This use of Thread.sleep() inside a suspend function should be replaced by delay()."
    private val threadFqName = FqName("java.lang.Thread")
    private val sleepName = Name.identifier("sleep")
    private val testScopeId = classIdOf("kotlinx.coroutines.test", "TestScope")

    context(context: CheckerContext, reporter: DiagnosticReporter)
    override fun check(expression: FirFunctionCall) {
        val anchor = if (isThreadSleep(expression.calleeReference.toResolvedCallableSymbol())) {
            expression.calleeReference.source?.takeIf { it.kind is KtRealSourceElementKind } ?: expression.source
        } else {
            sleepReferenceArgument(expression)?.source
        } ?: return
        if (!inSuspendContext()) return
        report(anchor, MESSAGE)
    }

    private fun sleepReferenceArgument(expression: FirFunctionCall): FirCallableReferenceAccess? =
        expression.argumentList.arguments.firstNotNullOfOrNull {
            (unwrapArgument(it) as? FirCallableReferenceAccess)
                ?.takeIf { reference -> isThreadSleep(reference.calleeReference.toResolvedCallableSymbol()) }
        }

    private fun isThreadSleep(symbol: FirCallableSymbol<*>?): Boolean {
        val id = symbol?.callableId ?: return false
        return id.callableName == sleepName && id.classId?.asSingleFqName() == threadFqName
    }

    // delay() in the runTest body or a TestScope receiver lambda or function runs on the test scheduler's
    // virtual clock, so a Thread.sleep there is a deliberate wall-clock wait and delay() would not replace it.
    private fun hasTestScopeReceiver(function: FirFunction): Boolean =
        function.receiverParameter?.typeRef?.coneTypeOrNull?.classId == testScopeId

    // The nearest enclosing function decides, passing through lambdas that run in place and the
    // initializers of local variables, which run in the enclosing function.
    context(context: CheckerContext)
    private fun inSuspendContext(): Boolean {
        val elements = context.containingElements
        for (index in elements.indices.reversed()) {
            val verdict = when (val element = elements[index]) {
                is FirAnonymousFunction -> when {
                    hasSuspendFunctionType(element) -> !hasTestScopeReceiver(element)
                    runsInPlace(elements, index, element) -> null
                    else -> false
                }
                is FirNamedFunction -> element.symbol.isSuspend && !hasTestScopeReceiver(element)
                is FirProperty -> if (element.isLocal) null else false
                is FirFunction, is FirClass -> false
                else -> null
            }
            if (verdict != null) return verdict
        }
        return false
    }
}
