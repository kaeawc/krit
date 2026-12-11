package dev.jasonpearson.krit.fir.oracle

import org.jetbrains.kotlin.diagnostics.DiagnosticReporter
import org.jetbrains.kotlin.fir.FirSession
import org.jetbrains.kotlin.fir.analysis.checkers.MppCheckerKind
import org.jetbrains.kotlin.fir.analysis.checkers.context.CheckerContext
import org.jetbrains.kotlin.fir.analysis.checkers.declaration.FirCallableDeclarationChecker
import org.jetbrains.kotlin.fir.analysis.checkers.declaration.FirClassChecker
import org.jetbrains.kotlin.fir.analysis.checkers.declaration.FirDeclarationChecker
import org.jetbrains.kotlin.fir.analysis.checkers.directOverriddenSymbolsSafe
import org.jetbrains.kotlin.fir.analysis.checkers.expression.FirBasicExpressionChecker
import org.jetbrains.kotlin.fir.analysis.checkers.expression.FirQualifiedAccessExpressionChecker
import org.jetbrains.kotlin.fir.analysis.checkers.expression.FirResolvedQualifierChecker
import org.jetbrains.kotlin.fir.analysis.checkers.type.FirResolvedTypeRefChecker
import org.jetbrains.kotlin.fir.declarations.FirAnonymousFunction
import org.jetbrains.kotlin.fir.declarations.FirCallableDeclaration
import org.jetbrains.kotlin.fir.declarations.FirClass
import org.jetbrains.kotlin.fir.declarations.FirFunction
import org.jetbrains.kotlin.fir.declarations.FirNamedFunction
import org.jetbrains.kotlin.fir.declarations.FirProperty
import org.jetbrains.kotlin.fir.declarations.utils.effectiveVisibility
import org.jetbrains.kotlin.fir.expressions.FirExpression
import org.jetbrains.kotlin.fir.expressions.FirFunctionCall
import org.jetbrains.kotlin.fir.expressions.FirNamedArgumentExpression
import org.jetbrains.kotlin.fir.expressions.FirQualifiedAccessExpression
import org.jetbrains.kotlin.fir.expressions.FirResolvedQualifier
import org.jetbrains.kotlin.fir.expressions.FirSmartCastExpression
import org.jetbrains.kotlin.fir.expressions.FirSpreadArgumentExpression
import org.jetbrains.kotlin.fir.expressions.FirStatement
import org.jetbrains.kotlin.fir.expressions.FirVarargArgumentsExpression
import org.jetbrains.kotlin.fir.expressions.resolvedArgumentMapping
import org.jetbrains.kotlin.fir.references.toResolvedBaseSymbol
import org.jetbrains.kotlin.fir.resolve.toSymbol
import org.jetbrains.kotlin.fir.symbols.SymbolInternals
import org.jetbrains.kotlin.fir.types.ConeClassLikeType
import org.jetbrains.kotlin.fir.types.ConeKotlinType
import org.jetbrains.kotlin.fir.types.ConeKotlinTypeProjection
import org.jetbrains.kotlin.fir.types.FirResolvedTypeRef
import org.jetbrains.kotlin.fir.types.FirTypeProjectionWithVariance
import org.jetbrains.kotlin.fir.types.FirTypeRef
import org.jetbrains.kotlin.fir.types.FirUserTypeRef
import org.jetbrains.kotlin.fir.types.abbreviatedType
import org.jetbrains.kotlin.fir.types.coneType
import org.jetbrains.kotlin.fir.types.resolvedType

/*
 * The checkers that record [PluginFacts] for custom rules' Resolver. Each one returns at once unless the active
 * oracle compile collects plugin facts (OracleCollector.pluginFacts), which only the custom-rule paths turn on, so a
 * plain oracle or check compile pays one thread-local probe per node.
 */

/** The plugin-fact context of the node being checked, or null when this compile records none. */
@OptIn(SymbolInternals::class)
context(context: CheckerContext)
private fun pluginScope(): PluginScope? {
    val collector = OracleCollectorRegistry.current() ?: return null
    val facts = collector.pluginFacts ?: return null
    val filePath = context.containingFileSymbol?.fir?.sourceFile?.path ?: return null
    val offsets = collector.offsetsFor(filePath) ?: return null
    return PluginScope(facts, filePath, offsets, PluginFactBuilder(context.session, facts, filePath))
}

private class PluginScope(
    val facts: PluginFacts,
    val filePath: String,
    val offsets: FileOffsetTable,
    val builder: PluginFactBuilder,
)

/** Records the type of every written expression: literals, `if` / `when` / `try`, lambdas, calls and accesses. */
internal object PluginExpressionTypeChecker : FirBasicExpressionChecker(MppCheckerKind.Common) {
    context(context: CheckerContext, reporter: DiagnosticReporter)
    override fun check(expression: FirStatement) {
        if (expression !is FirExpression) return
        val scope = pluginScope() ?: return
        // A smart cast shares its source with the access it refines, so it may be the only node with that source
        // that is not synthetic; its refined type wins over the declared one.
        val refined = expression is FirSmartCastExpression
        val source = if (refined) expression.originalExpression.source ?: expression.source else expression.source
        val key = PluginFacts.rangeKey(scope.offsets, source) ?: return
        val type = scope.builder.type(runCatching { expression.resolvedType }.getOrNull()) ?: return
        scope.facts.addType(scope.filePath, key, type, refined)
    }
}

/** Records a lambda's functional type: the compiler types the lambda's declaration, not an expression of its own. */
internal object PluginAnonymousFunctionChecker : FirDeclarationChecker<FirAnonymousFunction>(MppCheckerKind.Common) {
    context(context: CheckerContext, reporter: DiagnosticReporter)
    override fun check(declaration: FirAnonymousFunction) {
        val scope = pluginScope() ?: return
        val key = PluginFacts.rangeKey(scope.offsets, declaration.source) ?: return
        val type = scope.builder.type((declaration.typeRef as? FirResolvedTypeRef)?.coneType) ?: return
        scope.facts.addType(scope.filePath, key, type)
    }
}

/**
 * Records what each property access, variable reference, callable reference and call resolves to, keyed by its
 * callee name, and for a call also its receivers, argument mapping and type arguments, keyed by the callee name and
 * by the whole call.
 */
internal object PluginQualifiedAccessChecker : FirQualifiedAccessExpressionChecker(MppCheckerKind.Common) {
    context(context: CheckerContext, reporter: DiagnosticReporter)
    override fun check(expression: FirQualifiedAccessExpression) {
        val scope = pluginScope() ?: return
        // A target the compiler picked through an unresolved receiver is a guess (see ErrorInvolvement).
        if (ErrorInvolvement.calleeResolvedThroughError(expression)) return
        val target = expression.calleeReference.toResolvedBaseSymbol() ?: return
        val symbol = scope.builder.symbol(target) ?: return
        val calleeKey = PluginFacts.rangeKey(scope.offsets, expression.calleeReference.source)
        calleeKey?.let { scope.facts.addSymbol(scope.filePath, it, symbol) }
        // `::foo` is looked up by the callable reference expression as a whole too.
        PluginFacts.rangeKey(scope.offsets, expression.source)?.let { key ->
            if (expression !is FirFunctionCall) scope.facts.addSymbol(scope.filePath, key, symbol)
        }
        if (expression !is FirFunctionCall) return
        val call = callFact(expression, scope, symbol) ?: return
        calleeKey?.let { scope.facts.addCall(scope.filePath, it, call) }
        PluginFacts.rangeKey(scope.offsets, expression.source)?.let { scope.facts.addCall(scope.filePath, it, call) }
    }

    @OptIn(SymbolInternals::class)
    private fun callFact(call: FirFunctionCall, scope: PluginScope, target: dev.jasonpearson.krit.api.ResolvedSymbol): CallFact? {
        val builder = scope.builder
        val function = (call.calleeReference.toResolvedBaseSymbol()?.fir as? FirFunction)
        val parameters = function?.valueParameters.orEmpty()
        val mapping = runCatching { call.resolvedArgumentMapping }.getOrNull()
        val arguments = mutableListOf<ArgumentFact>()
        mapping?.forEach { (argument, parameter) ->
            val index = parameters.indexOf(parameter)
            val type = builder.type((parameter.returnTypeRef as? FirResolvedTypeRef)?.coneType)
            for (expression in unwrapArgument(argument)) {
                val key = PluginFacts.rangeKey(scope.offsets, expression.source) ?: continue
                arguments += ArgumentFact(parameter.name.asString(), index, type, parameter.isVararg, key)
            }
        }
        val filled = mapping?.values?.toSet().orEmpty()
        return CallFact(
            target = target,
            dispatchReceiverType = call.dispatchReceiver?.let { builder.type(runCatching { it.resolvedType }.getOrNull()) },
            extensionReceiverType = call.extensionReceiver?.let { builder.type(runCatching { it.resolvedType }.getOrNull()) },
            arguments = arguments,
            defaultedParameters = parameters.filter { it !in filled && it.defaultValue != null }.map { it.name.asString() },
            typeArguments = call.typeArguments.map { projection ->
                (projection as? FirTypeProjectionWithVariance)?.typeRef?.let { builder.type((it as? FirResolvedTypeRef)?.coneType) }
            },
            returnType = builder.type(runCatching { call.resolvedType }.getOrNull()),
        )
    }

    private fun unwrapArgument(argument: FirExpression): List<FirExpression> = when (argument) {
        is FirVarargArgumentsExpression -> argument.arguments.flatMap(::unwrapArgument)
        is FirNamedArgumentExpression -> unwrapArgument(argument.expression)
        is FirSpreadArgumentExpression -> unwrapArgument(argument.expression)
        else -> listOf(argument)
    }
}

/** Records the class a qualifier such as `Foo` in `Foo.bar()` names. */
internal object PluginResolvedQualifierChecker : FirResolvedQualifierChecker(MppCheckerKind.Common) {
    context(context: CheckerContext, reporter: DiagnosticReporter)
    override fun check(expression: FirResolvedQualifier) {
        val scope = pluginScope() ?: return
        val key = PluginFacts.rangeKey(scope.offsets, expression.source) ?: return
        val symbol = scope.builder.symbol(expression.qualifierSymbol) ?: return
        scope.facts.addSymbol(scope.filePath, key, symbol)
    }
}

/**
 * Records the type of every written type reference, and of each type reference nested in its type arguments, with
 * the class or type alias it names.
 */
internal object PluginTypeRefChecker : FirResolvedTypeRefChecker(MppCheckerKind.Common) {
    context(context: CheckerContext, reporter: DiagnosticReporter)
    override fun check(typeRef: FirResolvedTypeRef) {
        val scope = pluginScope() ?: return
        record(scope, context.session, typeRef, typeRef.coneType, typeRef.delegatedTypeRef)
    }

    private fun record(scope: PluginScope, session: FirSession, ref: FirTypeRef, cone: ConeKotlinType, written: FirTypeRef?) {
        val key = PluginFacts.rangeKey(scope.offsets, ref.source) ?: return
        val type = scope.builder.type(cone) ?: return
        // The type as the source wrote it: the alias, before expansion, whose arguments line up with the written ones.
        val asWritten = (cone.abbreviatedType ?: cone) as? ConeClassLikeType
        val named = asWritten?.lookupTag?.toSymbol(session)
        scope.facts.addTypeRef(scope.filePath, key, type, named?.let { scope.builder.symbol(it) })
        val user = written as? FirUserTypeRef ?: return
        val projections = user.qualifier.lastOrNull()?.typeArgumentList?.typeArguments.orEmpty()
        val arguments = asWritten?.typeArguments.orEmpty()
        if (projections.size != arguments.size) return
        projections.zip(arguments).forEach { (projection, argument) ->
            val nested = (projection as? FirTypeProjectionWithVariance)?.typeRef ?: return@forEach
            val argumentType = (argument as? ConeKotlinTypeProjection)?.type ?: return@forEach
            record(scope, session, nested, argumentType, nested as? FirUserTypeRef ?: (nested as? FirResolvedTypeRef)?.delegatedTypeRef)
        }
    }
}

/** Records a declared class's transitive supertypes and effective visibility. */
internal object PluginClassChecker : FirClassChecker(MppCheckerKind.Common) {
    context(context: CheckerContext, reporter: DiagnosticReporter)
    override fun check(declaration: FirClass) {
        val scope = pluginScope() ?: return
        val key = PluginFacts.rangeKey(scope.offsets, declaration.source) ?: return
        val supertypes = scope.builder.noteDeclaredClass(declaration.symbol)
        val visibility = PluginFactBuilder.visibility(runCatching { declaration.symbol.effectiveVisibility }.getOrNull())
        scope.facts.addDeclaration(scope.filePath, key, DeclarationFact(supertypes = supertypes, effectiveVisibility = visibility))
    }
}

/** Records what a declared function or property overrides, and its effective visibility. */
internal object PluginCallableChecker : FirCallableDeclarationChecker(MppCheckerKind.Common) {
    context(context: CheckerContext, reporter: DiagnosticReporter)
    override fun check(declaration: FirCallableDeclaration) {
        if (declaration !is FirNamedFunction && declaration !is FirProperty) return
        val scope = pluginScope() ?: return
        val key = PluginFacts.rangeKey(scope.offsets, declaration.source) ?: return
        val overridden = runCatching { declaration.symbol.directOverriddenSymbolsSafe() }.getOrElse { emptyList() }
            .mapNotNull { scope.builder.symbol(it) }
        val visibility = PluginFactBuilder.visibility(runCatching { declaration.symbol.effectiveVisibility }.getOrNull())
        scope.facts.addDeclaration(scope.filePath, key, DeclarationFact(overridden = overridden, effectiveVisibility = visibility))
    }
}
