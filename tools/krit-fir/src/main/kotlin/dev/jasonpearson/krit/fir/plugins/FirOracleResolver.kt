package dev.jasonpearson.krit.fir.plugins

import com.intellij.psi.PsiElement
import dev.jasonpearson.krit.api.EffectiveVisibilityKind
import dev.jasonpearson.krit.api.ResolvedArgument
import dev.jasonpearson.krit.api.ResolvedCall
import dev.jasonpearson.krit.api.ResolvedSymbol
import dev.jasonpearson.krit.api.ResolvedType
import dev.jasonpearson.krit.api.Resolver
import dev.jasonpearson.krit.fir.oracle.ExpressionPayload
import dev.jasonpearson.krit.fir.oracle.FileOffsetTable
import dev.jasonpearson.krit.fir.oracle.PluginFacts
import dev.jasonpearson.krit.fir.oracle.PluginFileFacts
import dev.jasonpearson.krit.fir.oracle.rangeKey
import org.jetbrains.kotlin.psi.KtCallExpression
import org.jetbrains.kotlin.psi.KtCallableDeclaration
import org.jetbrains.kotlin.psi.KtClassOrObject
import org.jetbrains.kotlin.psi.KtDeclaration
import org.jetbrains.kotlin.psi.KtExpression
import org.jetbrains.kotlin.psi.KtLambdaExpression
import org.jetbrains.kotlin.psi.KtNullableType
import org.jetbrains.kotlin.psi.KtParenthesizedExpression
import org.jetbrains.kotlin.psi.KtQualifiedExpression
import org.jetbrains.kotlin.psi.KtReferenceExpression
import org.jetbrains.kotlin.psi.KtTypeReference
import org.jetbrains.kotlin.psi.KtUserType
import org.jetbrains.kotlin.psi.psiUtil.getStrictParentOfType

/**
 * FIR-backed [`Resolver`] for plugin-rule hosting on the krit-fir
 * backend. Answers PSI-keyed questions about a single analyzed file by
 * looking up data the K2 oracle pass already collected.
 *
 * Resolution flow per query:
 *
 * 1. The PSI element's `textRange.startOffset` is mapped to 1-based
 *    `(line, col)` via the file's [FileOffsetTable].
 * 2. The resulting `"line:col"` key is looked up in the corresponding
 *    pre-computed map ([expressionsByKey] for call resolution and
 *    expression types, [lambdaSuspendByKey] for lambda functional
 *    suspend status).
 *
 * The structured queries (`typeOf`, `resolve`, `resolveCall`,
 * `resolveType`, `isSubtypeOf`, `supertypes`, `overriddenSymbols`,
 * `effectiveVisibility`) answer from [facts], which the oracle pass
 * records for custom rules only ([PluginFacts]), keyed by each node's
 * source range.
 */
internal class FirOracleResolver(
    private val expressionsByKey: Map<String, ExpressionPayload>,
    private val offsets: FileOffsetTable,
    private val lambdaSuspendByKey: Map<String, Boolean> = emptyMap(),
    private val facts: PluginFileFacts? = null,
) : Resolver {

    override fun isSuspendCall(call: KtCallExpression): Boolean =
        lookupCall(call)?.callTargetSuspend == true

    override fun resolvedCallFqName(call: KtCallExpression): String? {
        val payload = lookupCall(call) ?: return null
        // Return null when the symbol graph couldn't recover an FQN by
        // gating on `callTargetResolved` — an entry that fell back to
        // the lexical callee text isn't a real FQN.
        if (!payload.callTargetResolved) return null
        return payload.callTarget?.takeIf { it.isNotBlank() }
    }

    override fun isLambdaSuspend(lambda: KtLambdaExpression): Boolean {
        // The PSI offset for a lambda expression sits on the opening
        // brace. K2 records the FirAnonymousFunction's source against
        // the same offset, so a `"line:col"` round-trip lookup matches
        // the visited declaration.
        val range = lambda.textRange ?: return false
        val (line, col) = offsets.lineColAt(range.startOffset)
        return lambdaSuspendByKey["$line:$col"] == true
    }

    override fun expressionType(expression: KtExpression): String? {
        // The oracle pass populates [`ExpressionPayload.type`] for
        // function calls (via OracleExpressionChecker) and qualified
        // accesses — property reads, variable refs, receivers in
        // call chains (via OracleQualifiedAccessChecker). Both write
        // entries into `expressionsByKey` keyed by `"line:col"`, so a
        // single PSI offset → line:col lookup serves either source.
        // Other expressions (literals, when expressions, tries,
        // lambdas) fall back to the plugin facts' rendered type.
        val range = expression.textRange ?: return null
        val (line, col) = offsets.lineColAt(range.startOffset)
        val key = "$line:$col"
        val endByte = offsets.byteOffsetAt(range.endOffset)
        return expressionAt(key, endByte)?.type?.takeIf { it.isNotBlank() } ?: typeOf(expression)?.rendered
    }

    override fun typeOf(expression: KtExpression): ResolvedType? {
        val types = facts?.types ?: return null
        var current: KtExpression? = expression
        while (current != null) {
            types[keyOf(current)]?.let { return it }
            // The compiler drops parentheses, so `(x)` has the type of `x`.
            current = (current as? KtParenthesizedExpression)?.expression
        }
        return null
    }

    override fun resolve(reference: KtReferenceExpression): ResolvedSymbol? {
        val facts = facts ?: return null
        val element: PsiElement = when (reference) {
            is KtCallExpression -> reference.calleeExpression ?: reference
            else -> reference
        }
        facts.symbols[keyOf(element)]?.let { return it }
        facts.symbols[keyOf(reference)]?.let { return it }
        // `com.acme.Foo` in `com.acme.Foo.bar()` is one qualifier to the compiler.
        val qualified = reference.parent as? KtQualifiedExpression
        if (qualified != null && qualified.selectorExpression == reference) facts.symbols[keyOf(qualified)]?.let { return it }
        // A name in a type position names the class or alias of its type reference.
        val userType = reference.parent as? KtUserType
        if (userType != null && userType.referenceExpression == reference) {
            val typeReference = reference.getStrictParentOfType<KtTypeReference>()
            if (typeReference != null && outermostUserType(typeReference) == userType) {
                facts.typeRefSymbols[keyOf(typeReference)]?.let { return it }
            }
        }
        return null
    }

    override fun resolveCall(call: KtCallExpression): ResolvedCall? {
        val facts = facts ?: return null
        val fact = call.calleeExpression?.let { facts.calls[keyOf(it)] }
            ?: facts.calls[keyOf(call)]
            ?: (call.parent as? KtQualifiedExpression)?.takeIf { it.selectorExpression == call }?.let { facts.calls[keyOf(it)] }
            ?: return null
        val argumentExpressions = buildList {
            call.valueArguments.forEach { argument -> argument.getArgumentExpression()?.let(::add) }
        }.associateBy { keyOf(it) }
        return ResolvedCall(
            target = fact.target,
            dispatchReceiverType = fact.dispatchReceiverType,
            extensionReceiverType = fact.extensionReceiverType,
            arguments = fact.arguments.map { argument ->
                ResolvedArgument(
                    parameterName = argument.parameterName,
                    parameterIndex = argument.parameterIndex,
                    parameterType = argument.parameterType,
                    isVararg = argument.isVararg,
                    expression = argumentExpressions[argument.expressionKey],
                )
            },
            defaultedParameters = fact.defaultedParameters,
            typeArguments = fact.typeArguments,
            returnType = fact.returnType,
        )
    }

    override fun resolveType(typeReference: KtTypeReference): ResolvedType? = facts?.typeRefs?.get(keyOf(typeReference))

    override fun isSubtypeOf(type: ResolvedType, superFqName: String): Boolean {
        if (type.isError || type.isTypeParameter) return false
        val fqn = type.fqName ?: return false
        if (fqn == superFqName) return true
        return facts?.classSupertypes?.get(fqn)?.contains(superFqName) == true
    }

    override fun supertypes(declaration: KtClassOrObject): List<String> =
        facts?.declarations?.get(keyOf(declaration))?.supertypes
            ?: declaration.fqName?.asString()?.let { facts?.classSupertypes?.get(it) }
            ?: emptyList()

    override fun overriddenSymbols(declaration: KtCallableDeclaration): List<ResolvedSymbol> =
        facts?.declarations?.get(keyOf(declaration))?.overridden.orEmpty()

    override fun effectiveVisibility(declaration: KtDeclaration): EffectiveVisibilityKind? =
        facts?.declarations?.get(keyOf(declaration))?.effectiveVisibility

    private fun keyOf(element: PsiElement): String {
        val range = element.textRange
        return PluginFacts.rangeKey(offsets, range.startOffset, range.endOffset)
    }

    /** The user type a type reference names, through a nullable wrapper (`Foo?`). */
    private fun outermostUserType(typeReference: KtTypeReference): KtUserType? {
        var element = typeReference.typeElement
        while (element is KtNullableType) element = element.innerType
        return element as? KtUserType
    }

    /**
     * Picks the payload that spans exactly the node. A receiver and its qualified expression share a start, so
     * the oracle files the later one under [rangeKey]. An entry with a recorded end that differs from the node's
     * belongs to another expression and is not this node's type; only a legacy entry without an end matches by
     * start alone.
     */
    private fun expressionAt(key: String, endByte: Int): ExpressionPayload? {
        val plain = expressionsByKey[key]
        if (plain != null && (plain.endByte == 0 || plain.endByte == endByte)) return plain
        return expressionsByKey[rangeKey(key, endByte)]
    }

    private fun lookupCall(call: KtCallExpression): ExpressionPayload? {
        val range = call.textRange ?: return null
        val (line, col) = offsets.lineColAt(range.startOffset)
        return expressionsByKey["$line:$col"]
    }
}
