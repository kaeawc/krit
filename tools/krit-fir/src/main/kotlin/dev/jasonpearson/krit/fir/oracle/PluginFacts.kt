package dev.jasonpearson.krit.fir.oracle

import dev.jasonpearson.krit.api.EffectiveVisibilityKind
import dev.jasonpearson.krit.api.ResolvedAnnotation
import dev.jasonpearson.krit.api.ResolvedSymbol
import dev.jasonpearson.krit.api.ResolvedType
import dev.jasonpearson.krit.api.SymbolKind
import dev.jasonpearson.krit.api.SymbolOrigin
import org.jetbrains.kotlin.KtRealSourceElementKind
import org.jetbrains.kotlin.KtSourceElement
import org.jetbrains.kotlin.descriptors.ClassKind
import org.jetbrains.kotlin.descriptors.EffectiveVisibility
import org.jetbrains.kotlin.fir.FirSession
import org.jetbrains.kotlin.fir.declarations.toAnnotationClassId
import org.jetbrains.kotlin.fir.expressions.FirAnnotation
import org.jetbrains.kotlin.fir.expressions.FirCollectionLiteral
import org.jetbrains.kotlin.fir.expressions.FirEnumEntryDeserializedAccessExpression
import org.jetbrains.kotlin.fir.expressions.FirExpression
import org.jetbrains.kotlin.fir.expressions.FirGetClassCall
import org.jetbrains.kotlin.fir.expressions.FirLiteralExpression
import org.jetbrains.kotlin.fir.expressions.FirQualifiedAccessExpression
import org.jetbrains.kotlin.fir.expressions.FirVarargArgumentsExpression
import org.jetbrains.kotlin.fir.references.toResolvedCallableSymbol
import org.jetbrains.kotlin.fir.resolve.fullyExpandedType
import org.jetbrains.kotlin.fir.resolve.lookupSuperTypes
import org.jetbrains.kotlin.fir.resolve.toSymbol
import org.jetbrains.kotlin.fir.symbols.FirBasedSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirCallableSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirClassLikeSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirConstructorSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirEnumEntrySymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirFieldSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirFunctionSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirLocalPropertySymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirPropertySymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirRegularClassSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirTypeAliasSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirTypeParameterSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirValueParameterSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirVariableSymbol
import org.jetbrains.kotlin.fir.types.ConeClassLikeType
import org.jetbrains.kotlin.fir.types.ConeDefinitelyNotNullType
import org.jetbrains.kotlin.fir.types.ConeErrorType
import org.jetbrains.kotlin.fir.types.ConeFlexibleType
import org.jetbrains.kotlin.fir.types.ConeKotlinType
import org.jetbrains.kotlin.fir.types.ConeKotlinTypeProjection
import org.jetbrains.kotlin.fir.types.ConeTypeParameterType
import org.jetbrains.kotlin.fir.types.abbreviatedType
import org.jetbrains.kotlin.fir.types.isMarkedNullable
import org.jetbrains.kotlin.fir.types.renderReadable
import org.jetbrains.kotlin.fir.types.resolvedType
import org.jetbrains.kotlin.fir.unwrapFakeOverrides

/**
 * One call's resolution as [PluginFileFacts.calls] keeps it. [arguments] carry the range key of each argument
 * expression; the resolver matches them to the PSI arguments of the call it is asked about.
 */
class CallFact(
    val target: ResolvedSymbol,
    val dispatchReceiverType: ResolvedType?,
    val extensionReceiverType: ResolvedType?,
    val arguments: List<ArgumentFact>,
    val defaultedParameters: List<String>,
    val typeArguments: List<ResolvedType?>,
    val returnType: ResolvedType?,
)

/** One argument of a [CallFact]: the parameter it fills, and the [rangeKey][PluginFacts.rangeKey] of its expression. */
class ArgumentFact(
    val parameterName: String,
    val parameterIndex: Int,
    val parameterType: ResolvedType?,
    val isVararg: Boolean,
    val expressionKey: String,
)

/** Facts about a class or callable declared in the file. */
class DeclarationFact(
    val supertypes: List<String> = emptyList(),
    val overridden: List<ResolvedSymbol> = emptyList(),
    val effectiveVisibility: EffectiveVisibilityKind? = null,
)

/**
 * The facts a custom rule's [dev.jasonpearson.krit.api.Resolver] answers from, for one file. They stay in the
 * krit-fir process (the plugin rules run here) and never go on the wire. Every map is keyed by
 * [PluginFacts.rangeKey] of the source range the fact describes.
 */
class PluginFileFacts(
    val types: Map<String, ResolvedType> = emptyMap(),
    val symbols: Map<String, ResolvedSymbol> = emptyMap(),
    val calls: Map<String, CallFact> = emptyMap(),
    val typeRefs: Map<String, ResolvedType> = emptyMap(),
    val typeRefSymbols: Map<String, ResolvedSymbol> = emptyMap(),
    val declarations: Map<String, DeclarationFact> = emptyMap(),
    /** Transitive supertype FQNs of every class a recorded type or declaration names, by class FQN. */
    val classSupertypes: Map<String, List<String>> = emptyMap(),
)

/**
 * Collects [PluginFileFacts] during an oracle compile that serves custom rules which declare `NEEDS_RESOLVER`
 * ([OracleCollector.pluginFacts]). The plugin checkers ([PluginFactCheckers.kt]) write here; like the collector it is
 * used from the compiling thread only.
 */
internal class PluginFacts {
    private class FileBuffer {
        val types = HashMap<String, ResolvedType>()
        val symbols = HashMap<String, ResolvedSymbol>()
        val calls = HashMap<String, CallFact>()
        val typeRefs = HashMap<String, ResolvedType>()
        val typeRefSymbols = HashMap<String, ResolvedSymbol>()
        val declarations = HashMap<String, DeclarationFact>()
        val classes = LinkedHashSet<String>()
    }

    private val buffers = HashMap<String, FileBuffer>()
    private val supertypesByClass = HashMap<String, List<String>>()

    /** The files with recorded facts. */
    val files: Set<String> get() = buffers.keys

    private fun buffer(filePath: String) = buffers.getOrPut(filePath) { FileBuffer() }

    /** Records [type] at [key]. A smart cast's refined type replaces the declared type of the same range. */
    fun addType(filePath: String, key: String, type: ResolvedType, refined: Boolean = false) {
        val types = buffer(filePath).types
        if (refined) types[key] = type else types.putIfAbsent(key, type)
    }

    fun addSymbol(filePath: String, key: String, symbol: ResolvedSymbol) {
        buffer(filePath).symbols.putIfAbsent(key, symbol)
    }

    fun addCall(filePath: String, key: String, call: CallFact) {
        buffer(filePath).calls.putIfAbsent(key, call)
    }

    fun addTypeRef(filePath: String, key: String, type: ResolvedType, symbol: ResolvedSymbol?) {
        val file = buffer(filePath)
        file.typeRefs.putIfAbsent(key, type)
        if (symbol != null) file.typeRefSymbols.putIfAbsent(key, symbol)
    }

    fun addDeclaration(filePath: String, key: String, fact: DeclarationFact) {
        buffer(filePath).declarations.putIfAbsent(key, fact)
    }

    /** Notes that [filePath] names class [fqn], so [forFile] carries its supertypes. */
    fun noteClass(filePath: String, fqn: String, supertypes: () -> List<String>) {
        buffer(filePath).classes.add(fqn)
        if (fqn !in supertypesByClass) supertypesByClass[fqn] = supertypes()
    }

    /** The facts recorded for [filePath], or null when none were. */
    fun forFile(filePath: String): PluginFileFacts? {
        val file = buffers[filePath] ?: return null
        return PluginFileFacts(
            types = file.types.toMap(),
            symbols = file.symbols.toMap(),
            calls = file.calls.toMap(),
            typeRefs = file.typeRefs.toMap(),
            typeRefSymbols = file.typeRefSymbols.toMap(),
            declarations = file.declarations.toMap(),
            classSupertypes = file.classes.associateWith { supertypesByClass[it].orEmpty() },
        )
    }

    companion object {
        /** The key of a source range: its start and end as 1-based `line:col`, `"l:c-l:c"`. */
        fun rangeKey(offsets: FileOffsetTable, startOffset: Int, endOffset: Int): String {
            val (sl, sc) = offsets.lineColAt(startOffset)
            val (el, ec) = offsets.lineColAt(endOffset)
            return "$sl:$sc-$el:$ec"
        }

        /** [rangeKey] of a real (written) source element, or null for a synthetic one. */
        fun rangeKey(offsets: FileOffsetTable, source: KtSourceElement?): String? {
            if (source == null || source.kind !is KtRealSourceElementKind) return null
            return rangeKey(offsets, source.startOffset, source.endOffset)
        }
    }
}

/**
 * Converts compiler types and symbols into the rule API's value types, noting every class it names on [facts] so the
 * file's facts carry that class's supertypes.
 */
internal class PluginFactBuilder(
    private val session: FirSession,
    private val facts: PluginFacts,
    private val filePath: String,
) {
    fun type(cone: ConeKotlinType?): ResolvedType? {
        if (cone == null) return null
        return runCatching { convert(cone) }.getOrNull()
    }

    private fun convert(cone: ConeKotlinType): ResolvedType {
        val rendered = runCatching { cone.renderFqn() }.getOrElse { cone.toString() }
        return when (cone) {
            is ConeErrorType -> ResolvedType(fqName = null, isError = true, rendered = rendered)
            is ConeFlexibleType -> convert(cone.lowerBound).copy(isPlatform = true, rendered = rendered)
            is ConeDefinitelyNotNullType -> convert(cone.original).copy(nullable = false, rendered = rendered)
            is ConeTypeParameterType ->
                ResolvedType(cone.lookupTag.name.asString(), nullable = cone.isMarkedNullable, isTypeParameter = true, rendered = rendered)
            is ConeClassLikeType -> {
                val written = cone.abbreviatedType as? ConeClassLikeType ?: cone
                val alias = (written.lookupTag.toSymbol(session) as? FirTypeAliasSymbol)?.classId?.asFqNameString()
                val expanded = cone.fullyExpandedType(session)
                if (expanded is ConeErrorType) return ResolvedType(fqName = null, isError = true, rendered = rendered)
                val fqn = expanded.lookupTag.classId.asFqNameString()
                noteClass(expanded)
                ResolvedType(
                    fqName = fqn,
                    nullable = expanded.isMarkedNullable,
                    arguments = expanded.typeArguments.map { (it as? ConeKotlinTypeProjection)?.type?.let(::convert) },
                    typeAliasFqName = alias,
                    rendered = rendered,
                )
            }
            else -> ResolvedType(fqName = null, rendered = runCatching { cone.renderReadable() }.getOrElse { rendered })
        }
    }

    private fun noteClass(type: ConeClassLikeType) {
        val fqn = type.lookupTag.classId.asFqNameString()
        facts.noteClass(filePath, fqn) {
            val symbol = type.lookupTag.toSymbol(session) as? FirClassLikeSymbol<*> ?: return@noteClass emptyList()
            supertypesOf(symbol)
        }
    }

    /** [symbol]'s transitive supertype FQNs, without duplicates. */
    fun supertypesOf(symbol: FirClassLikeSymbol<*>): List<String> =
        runCatching {
            lookupSuperTypes(symbol, lookupInterfaces = true, deep = true, useSiteSession = session)
                .map { it.lookupTag.classId.asFqNameString() }
                .distinct()
        }.getOrElse { emptyList() }

    /** Notes a class declared in the file, so [PluginFileFacts.classSupertypes] carries it. */
    fun noteDeclaredClass(symbol: FirClassLikeSymbol<*>): List<String> {
        val supertypes = supertypesOf(symbol)
        facts.noteClass(filePath, symbol.classId.asFqNameString()) { supertypes }
        return supertypes
    }

    fun symbol(raw: FirBasedSymbol<*>?): ResolvedSymbol? {
        if (raw == null) return null
        return runCatching { convertSymbol(raw) }.getOrNull()
    }

    private fun convertSymbol(raw: FirBasedSymbol<*>): ResolvedSymbol? {
        val symbol = if (raw is FirCallableSymbol<*>) raw.unwrapFakeOverrides() else raw
        val origin = if (symbol.moduleData.session.kind == FirSession.Kind.Source) SymbolOrigin.SOURCE else SymbolOrigin.LIBRARY
        val annotations = annotationsOf(symbol)
        return when (symbol) {
            is FirClassLikeSymbol<*> -> {
                val kind = when {
                    symbol is FirTypeAliasSymbol -> SymbolKind.TYPE_ALIAS
                    symbol is FirRegularClassSymbol -> when (symbol.classKind) {
                        ClassKind.INTERFACE -> SymbolKind.INTERFACE
                        ClassKind.OBJECT -> SymbolKind.OBJECT
                        ClassKind.ENUM_CLASS -> SymbolKind.ENUM_CLASS
                        ClassKind.ENUM_ENTRY -> SymbolKind.ENUM_ENTRY
                        ClassKind.ANNOTATION_CLASS -> SymbolKind.ANNOTATION_CLASS
                        ClassKind.CLASS -> SymbolKind.CLASS
                    }
                    else -> SymbolKind.OBJECT
                }
                ResolvedSymbol(
                    fqName = symbol.classId.asFqNameString(),
                    kind = kind,
                    containingClassFqName = symbol.classId.outerClassId?.asFqNameString(),
                    annotations = annotations,
                    origin = origin,
                )
            }
            is FirCallableSymbol<*> -> {
                val kind = when (symbol) {
                    is FirConstructorSymbol -> SymbolKind.CONSTRUCTOR
                    is FirFunctionSymbol<*> -> SymbolKind.FUNCTION
                    is FirEnumEntrySymbol -> SymbolKind.ENUM_ENTRY
                    is FirValueParameterSymbol -> SymbolKind.VALUE_PARAMETER
                    is FirLocalPropertySymbol -> SymbolKind.LOCAL_VARIABLE
                    is FirFieldSymbol -> SymbolKind.FIELD
                    is FirPropertySymbol -> if (symbol.isLocal) SymbolKind.LOCAL_VARIABLE else SymbolKind.PROPERTY
                    is FirVariableSymbol<*> -> SymbolKind.PROPERTY
                    else -> SymbolKind.UNKNOWN
                }
                val local = kind == SymbolKind.LOCAL_VARIABLE || kind == SymbolKind.VALUE_PARAMETER
                val id = symbol.callableId
                val fqn = if (local || id == null) symbol.name.asString() else id.asSingleFqName().asString()
                ResolvedSymbol(
                    fqName = fqn,
                    kind = kind,
                    containingClassFqName = if (local) null else id?.classId?.asFqNameString(),
                    annotations = annotations,
                    origin = origin,
                )
            }
            is FirTypeParameterSymbol -> ResolvedSymbol(symbol.name.asString(), SymbolKind.TYPE_PARAMETER, origin = origin)
            else -> null
        }
    }

    private fun annotationsOf(symbol: FirBasedSymbol<*>): List<ResolvedAnnotation> =
        runCatching { symbol.resolvedAnnotationsWithArguments }.getOrElse { emptyList() }
            .mapNotNull { annotation(it) }

    fun annotation(annotation: FirAnnotation): ResolvedAnnotation? {
        val fqn = annotation.toAnnotationClassId(session)?.asFqNameString() ?: return null
        val arguments = LinkedHashMap<String, String>()
        for ((name, value) in annotation.argumentMapping.mapping) {
            renderValue(value)?.let { arguments[name.asString()] = it }
        }
        return ResolvedAnnotation(fqn, arguments)
    }

    private fun renderValue(value: FirExpression): String? = runCatching {
        when (value) {
            is FirLiteralExpression -> value.value?.toString() ?: "null"
            is FirEnumEntryDeserializedAccessExpression ->
                "${value.enumClassId.asFqNameString()}.${value.enumEntryName.asString()}"
            is FirGetClassCall -> {
                val kclass = value.resolvedType as? ConeClassLikeType
                val target = (kclass?.typeArguments?.firstOrNull() as? ConeKotlinTypeProjection)?.type as? ConeClassLikeType
                target?.lookupTag?.classId?.asFqNameString()?.let { "$it::class" }
            }
            is FirAnnotation -> annotation(value)?.let { "@${it.fqName}" }
            is FirCollectionLiteral -> value.argumentList.arguments.mapNotNull(::renderValue).joinToString(", ", "[", "]")
            is FirVarargArgumentsExpression -> value.arguments.mapNotNull(::renderValue).joinToString(", ", "[", "]")
            is FirQualifiedAccessExpression -> {
                val target = value.calleeReference.toResolvedCallableSymbol()
                if (target is FirEnumEntrySymbol) target.callableId.asSingleFqName().asString()
                else target?.callableId?.asSingleFqName()?.asString()
            }
            else -> null
        }
    }.getOrNull()

    companion object {
        fun visibility(visibility: EffectiveVisibility?): EffectiveVisibilityKind? = when (visibility) {
            null, EffectiveVisibility.Unknown -> null
            EffectiveVisibility.Public -> EffectiveVisibilityKind.PUBLIC
            EffectiveVisibility.Local -> EffectiveVisibilityKind.LOCAL
            EffectiveVisibility.PrivateInClass, EffectiveVisibility.PrivateInFile -> EffectiveVisibilityKind.PRIVATE
            is EffectiveVisibility.Protected, EffectiveVisibility.ProtectedBound -> EffectiveVisibilityKind.PROTECTED
            else -> {
                val name = visibility.toString().lowercase()
                when {
                    name.contains("internal") -> EffectiveVisibilityKind.INTERNAL
                    name.contains("protected") -> EffectiveVisibilityKind.PROTECTED
                    name.contains("private") -> EffectiveVisibilityKind.PRIVATE
                    else -> EffectiveVisibilityKind.PUBLIC
                }
            }
        }
    }
}
