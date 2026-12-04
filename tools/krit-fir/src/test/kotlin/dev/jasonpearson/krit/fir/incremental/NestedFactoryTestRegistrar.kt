@file:OptIn(
    org.jetbrains.kotlin.compiler.plugin.ExperimentalCompilerApi::class,
    org.jetbrains.kotlin.ir.symbols.UnsafeDuringIrConstructionAPI::class,
)

package dev.jasonpearson.krit.fir.incremental

import org.jetbrains.kotlin.GeneratedDeclarationKey
import org.jetbrains.kotlin.backend.common.extensions.IrGenerationExtension
import org.jetbrains.kotlin.backend.common.extensions.IrPluginContext
import org.jetbrains.kotlin.backend.common.lower.DeclarationIrBuilder
import org.jetbrains.kotlin.compiler.plugin.CompilerPluginRegistrar
import org.jetbrains.kotlin.config.CompilerConfiguration
import org.jetbrains.kotlin.fir.FirSession
import org.jetbrains.kotlin.fir.declarations.FirDeclarationOrigin
import org.jetbrains.kotlin.fir.extensions.DeclarationGenerationContext
import org.jetbrains.kotlin.fir.extensions.FirDeclarationGenerationExtension
import org.jetbrains.kotlin.fir.extensions.FirDeclarationPredicateRegistrar
import org.jetbrains.kotlin.fir.extensions.FirExtensionRegistrar
import org.jetbrains.kotlin.fir.extensions.FirExtensionRegistrarAdapter
import org.jetbrains.kotlin.fir.extensions.FirSupertypeGenerationExtension
import org.jetbrains.kotlin.fir.declarations.FirClassLikeDeclaration
import org.jetbrains.kotlin.fir.types.ConeKotlinType
import org.jetbrains.kotlin.fir.types.FirResolvedTypeRef
import org.jetbrains.kotlin.fir.types.constructClassLikeType
import org.jetbrains.kotlin.ir.types.classOrNull
import org.jetbrains.kotlin.ir.util.hasAnnotation
import org.jetbrains.kotlin.name.StandardClassIds
import org.jetbrains.kotlin.fir.extensions.predicate.DeclarationPredicate
import org.jetbrains.kotlin.fir.extensions.predicate.LookupPredicate
import org.jetbrains.kotlin.fir.resolve.providers.symbolProvider
import org.jetbrains.kotlin.fir.types.classId
import org.jetbrains.kotlin.fir.backend.FirMetadataSource
import org.jetbrains.kotlin.fir.builder.buildPackageDirective
import org.jetbrains.kotlin.fir.declarations.builder.buildFile
import org.jetbrains.kotlin.descriptors.impl.EmptyPackageFragmentDescriptor
import org.jetbrains.kotlin.ir.UNDEFINED_OFFSET
import org.jetbrains.kotlin.ir.builders.declarations.buildFun
import org.jetbrains.kotlin.ir.builders.declarations.buildValueParameter
import org.jetbrains.kotlin.ir.declarations.IrDeclaration
import org.jetbrains.kotlin.ir.declarations.IrParameterKind
import org.jetbrains.kotlin.ir.declarations.impl.IrFileImpl
import org.jetbrains.kotlin.ir.util.NaiveSourceBasedFileEntryImpl
import org.jetbrains.kotlin.ir.util.addChild
import org.jetbrains.kotlin.ir.util.addFile
import org.jetbrains.kotlin.ir.util.defaultType
import org.jetbrains.kotlin.ir.util.fileEntry
import org.jetbrains.kotlin.ir.util.parentClassOrNull
import org.jetbrains.kotlin.fir.extensions.predicateBasedProvider
import org.jetbrains.kotlin.fir.plugin.createConstructor
import org.jetbrains.kotlin.fir.plugin.createMemberFunction
import org.jetbrains.kotlin.fir.plugin.createNestedClass
import org.jetbrains.kotlin.fir.symbols.impl.FirClassLikeSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirClassSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirConstructorSymbol
import org.jetbrains.kotlin.fir.symbols.impl.FirNamedFunctionSymbol
import org.jetbrains.kotlin.ir.IrElement
import org.jetbrains.kotlin.ir.builders.irDelegatingConstructorCall
import org.jetbrains.kotlin.ir.builders.irInt
import org.jetbrains.kotlin.ir.builders.irReturn
import org.jetbrains.kotlin.ir.declarations.IrClass
import org.jetbrains.kotlin.ir.declarations.IrConstructor
import org.jetbrains.kotlin.ir.declarations.IrDeclarationOrigin
import org.jetbrains.kotlin.ir.declarations.IrModuleFragment
import org.jetbrains.kotlin.ir.declarations.IrSimpleFunction
import org.jetbrains.kotlin.ir.expressions.IrConstructorCall
import org.jetbrains.kotlin.ir.expressions.impl.IrInstanceInitializerCallImpl
import org.jetbrains.kotlin.ir.util.classId
import org.jetbrains.kotlin.ir.util.constructors
import org.jetbrains.kotlin.ir.util.parentAsClass
import org.jetbrains.kotlin.ir.visitors.IrVisitorVoid
import org.jetbrains.kotlin.ir.visitors.acceptChildrenVoid
import org.jetbrains.kotlin.name.CallableId
import org.jetbrains.kotlin.name.ClassId
import org.jetbrains.kotlin.name.FqName
import org.jetbrains.kotlin.name.Name
import org.jetbrains.kotlin.name.SpecialNames
import java.io.File
import java.util.concurrent.atomic.AtomicInteger

/**
 * A minimal compiler plugin for the tests, shaped like a DI plugin (#2205): its FIR extension gives every class
 * annotated `@gen.Gen` a nested `Factory` class with a constructor and `create(): Int`, and its IR extension fills
 * their bodies and then requires the factory of every `@Gen` class a constructor call names. A factory whose class
 * sits in a file the module's IR lacks was never filled, so the IR extension throws, naming the class and no file.
 *
 * Its IR extension also writes a hint for every `@Gen` class, as DI plugins write contribution hints: a top-level
 * `genhints.gen(contributed: <class>)` in metadata. Its FIR extension gives every class annotated `@gen.Collect` a
 * `has<Name>(): Int` for each `@Gen` class, found in source and from the hints on the classpath; a slice that reads
 * a class from the snapshot sees it only through its hint.
 *
 * Like a DI graph, a class annotated `@gen.Graph` gets every interface annotated `@gen.Contributes` as a supertype,
 * found by predicate, so the graph's file records no lookup of it. The IR extension throws when a graph's supertype
 * is not declared in the module's IR, naming no file.
 */
class NestedFactoryTestRegistrar : CompilerPluginRegistrar() {
    override val pluginId = "krit.test.nested-factory"
    override val supportsK2 = true

    override fun ExtensionStorage.registerExtensions(configuration: CompilerConfiguration) {
        FirExtensionRegistrarAdapter.registerExtension(object : FirExtensionRegistrar() {
            override fun ExtensionRegistrarContext.configurePlugin() {
                +::NestedFactoryFirGenerator
                +::ContributionSupertypeGenerator
            }
        })
        IrGenerationExtension.registerExtension(NestedFactoryIrGenerator())
    }

    companion object {
        /** How many times the IR extension ran. */
        val irRuns = AtomicInteger()
    }
}

private object NestedFactoryKey : GeneratedDeclarationKey()

private val GEN = FqName("gen.Gen")
private val FACTORY = Name.identifier("Factory")
private val CREATE = Name.identifier("create")
private val GEN_PREDICATE = DeclarationPredicate.create { annotated(GEN) }
private val GEN_LOOKUP = LookupPredicate.create { annotated(GEN) }
private val COLLECT_PREDICATE = DeclarationPredicate.create { annotated(FqName("gen.Collect")) }
private val CONTRIBUTES_LOOKUP = LookupPredicate.create { annotated(FqName("gen.Contributes")) }
private val GRAPH = FqName("gen.Graph")
private val GRAPH_PREDICATE = DeclarationPredicate.create { annotated(GRAPH) }
private val HINTS = FqName("genhints")
private val HINT = Name.identifier("gen")

private class NestedFactoryFirGenerator(session: FirSession) : FirDeclarationGenerationExtension(session) {
    override fun FirDeclarationPredicateRegistrar.registerPredicates() {
        register(GEN_PREDICATE, GEN_LOOKUP, COLLECT_PREDICATE)
    }

    private fun FirClassSymbol<*>.isGen() = session.predicateBasedProvider.matches(GEN_PREDICATE, this)
    private fun FirClassSymbol<*>.isFactory() = (origin as? FirDeclarationOrigin.Plugin)?.key == NestedFactoryKey
    private fun FirClassSymbol<*>.isCollect() = session.predicateBasedProvider.matches(COLLECT_PREDICATE, this)

    // The `has<Name>` members of a `@Collect` class: the `@Gen` classes in source, plus those the hints name.
    private fun collected(): Set<Name> {
        val inSource = session.predicateBasedProvider.getSymbolsByPredicate(GEN_LOOKUP)
            .mapNotNull { (it as? FirClassSymbol<*>)?.classId?.shortClassName }
        val hinted = session.symbolProvider.getTopLevelFunctionSymbols(HINTS, HINT)
            .mapNotNull { it.valueParameterSymbols.firstOrNull()?.resolvedReturnType?.classId?.shortClassName }
        return (inSource + hinted).mapTo(HashSet()) { Name.identifier("has${it.asString()}") }
    }

    override fun getNestedClassifiersNames(
        classSymbol: FirClassSymbol<*>, context: DeclarationGenerationContext.Nested,
    ): Set<Name> = if (classSymbol.isGen()) setOf(FACTORY) else emptySet()

    override fun generateNestedClassLikeDeclaration(
        owner: FirClassSymbol<*>, name: Name, context: DeclarationGenerationContext.Nested,
    ): FirClassLikeSymbol<*>? =
        if (name == FACTORY && owner.isGen()) createNestedClass(owner, name, NestedFactoryKey).symbol else null

    override fun getCallableNamesForClass(
        classSymbol: FirClassSymbol<*>, context: DeclarationGenerationContext.Member,
    ): Set<Name> = when {
        classSymbol.isFactory() -> setOf(SpecialNames.INIT, CREATE)
        classSymbol.isCollect() -> collected()
        else -> emptySet()
    }

    override fun generateConstructors(context: DeclarationGenerationContext.Member): List<FirConstructorSymbol> {
        val owner = context.owner
        if (!owner.isFactory()) return emptyList()
        val constructor = createConstructor(
            owner, NestedFactoryKey, isPrimary = true, generateDelegatedNoArgConstructorCall = true,
        )
        return listOf(constructor.symbol)
    }

    override fun generateFunctions(
        callableId: CallableId, context: DeclarationGenerationContext.Member?,
    ): List<FirNamedFunctionSymbol> {
        val owner = context?.owner ?: return emptyList()
        val name = callableId.callableName
        val wanted = if (owner.isFactory()) name == CREATE else owner.isCollect() && name in collected()
        if (!wanted) return emptyList()
        val intType = session.builtinTypes.intType.coneType
        return listOf(createMemberFunction(owner, NestedFactoryKey, name, intType).symbol)
    }
}

private class ContributionSupertypeGenerator(session: FirSession) : FirSupertypeGenerationExtension(session) {
    override fun FirDeclarationPredicateRegistrar.registerPredicates() {
        register(CONTRIBUTES_LOOKUP, GRAPH_PREDICATE)
    }

    override fun needTransformSupertypes(declaration: FirClassLikeDeclaration): Boolean =
        session.predicateBasedProvider.matches(GRAPH_PREDICATE, declaration)

    override fun computeAdditionalSupertypes(
        classLikeDeclaration: FirClassLikeDeclaration,
        resolvedSupertypes: List<FirResolvedTypeRef>,
        typeResolver: TypeResolveService,
    ): List<ConeKotlinType> = session.predicateBasedProvider.getSymbolsByPredicate(CONTRIBUTES_LOOKUP)
        .filterIsInstance<FirClassSymbol<*>>()
        .map { it.classId.constructClassLikeType() }
}

private class NestedFactoryIrGenerator : IrGenerationExtension {
    private fun IrDeclaration.isGenerated() = (origin as? IrDeclarationOrigin.GeneratedByPlugin)?.pluginKey == NestedFactoryKey
    private fun IrClass.isFactory() = isGenerated()

    override fun generate(moduleFragment: IrModuleFragment, pluginContext: IrPluginContext) {
        NestedFactoryTestRegistrar.irRuns.incrementAndGet()
        val filled = HashSet<ClassId>()
        val hints = ArrayList<IrClass>()
        val builtIns = pluginContext.irBuiltIns
        val anyConstructor = builtIns.anyClass.owner.constructors.single()
        fun body(start: Int, end: Int) = pluginContext.irFactory.createBlockBody(start, end)
        moduleFragment.acceptChildrenVoid(object : IrVisitorVoid() {
            override fun visitElement(element: IrElement) = element.acceptChildrenVoid(this)
            override fun visitClass(declaration: IrClass) {
                if (declaration.isFactory()) {
                    for (member in declaration.declarations) if (member is IrConstructor) {
                        val builder = DeclarationIrBuilder(pluginContext, member.symbol)
                        member.body = body(member.startOffset, member.endOffset).apply {
                            statements += builder.irDelegatingConstructorCall(anyConstructor)
                            statements += IrInstanceInitializerCallImpl(
                                member.startOffset, member.endOffset, declaration.symbol, builtIns.unitType,
                            )
                        }
                    }
                    declaration.classId?.let { filled += it }
                    declaration.parentClassOrNull?.let { owner -> hints += owner }
                }
                // `create` of a factory and `has<Name>` of a `@Collect` class return 1.
                for (member in declaration.declarations) {
                    if (member !is IrSimpleFunction || !member.isGenerated() || member.body != null) continue
                    val builder = DeclarationIrBuilder(pluginContext, member.symbol)
                    member.body = body(member.startOffset, member.endOffset).apply {
                        statements += builder.irReturn(builder.irInt(1))
                    }
                }
                super.visitClass(declaration)
            }
        })
        for (owner in hints) writeHint(owner, moduleFragment, pluginContext)
        val declared = HashSet<ClassId>()
        val graphs = ArrayList<IrClass>()
        moduleFragment.acceptChildrenVoid(object : IrVisitorVoid() {
            override fun visitElement(element: IrElement) = element.acceptChildrenVoid(this)
            override fun visitClass(declaration: IrClass) {
                declaration.classId?.let { declared += it }
                if (declaration.hasAnnotation(GRAPH)) graphs += declaration
                super.visitClass(declaration)
            }
        })
        for (graph in graphs) for (supertype in graph.superTypes) {
            val id = supertype.classOrNull?.owner?.classId ?: continue
            if (id != StandardClassIds.Any && id !in declared) error("Could not find contribution $id")
        }
        moduleFragment.acceptChildrenVoid(object : IrVisitorVoid() {
            override fun visitElement(element: IrElement) = element.acceptChildrenVoid(this)
            override fun visitConstructorCall(expression: IrConstructorCall) {
                val factory = expression.symbol.owner.parentAsClass
                if (factory.isFactory() && factory.classId !in filled) {
                    error("Could not find generated factory ${factory.classId}")
                }
                super.visitConstructorCall(expression)
            }
        })
    }
}

/** `genhints.gen(contributed: <owner>)` in a file of its own beside [owner]'s, written to metadata. */
private fun writeHint(owner: IrClass, module: IrModuleFragment, context: IrPluginContext) {
    val function = context.irFactory.buildFun {
        name = HINT
        returnType = context.irBuiltIns.unitType
    }.apply {
        parameters += buildValueParameter(this) {
            name = Name.identifier("contributed")
            type = owner.defaultType
            kind = IrParameterKind.Regular
        }
        body = context.irFactory.createBlockBody(UNDEFINED_OFFSET, UNDEFINED_OFFSET)
    }
    val fileName = "${owner.name.asString()}GenHint.kt"
    val firFile = buildFile {
        moduleData = (owner.metadata as FirMetadataSource.Class).fir.moduleData
        origin = FirDeclarationOrigin.Synthetic.PluginFile
        packageDirective = buildPackageDirective { packageFqName = HINTS }
        name = fileName
    }
    val path = File(owner.fileEntry.name).resolveSibling(fileName).absolutePath
    val file = IrFileImpl(
        NaiveSourceBasedFileEntryImpl(path), EmptyPackageFragmentDescriptor(module.descriptor, HINTS), module,
    ).also { it.metadata = FirMetadataSource.File(firFile) }
    module.addFile(file)
    file.addChild(function)
    context.metadataDeclarationRegistrar.registerFunctionAsMetadataVisible(function)
}
