@file:OptIn(org.jetbrains.kotlin.fir.declarations.DirectDeclarationsAccess::class)

package dev.jasonpearson.krit.fir.incremental

import org.jetbrains.kotlin.KtLightSourceElement
import org.jetbrains.kotlin.KtPsiSourceElement
import org.jetbrains.kotlin.KtSourceElement
import org.jetbrains.kotlin.fir.FirElement
import org.jetbrains.kotlin.fir.declarations.FirCallableDeclaration
import org.jetbrains.kotlin.fir.declarations.FirDeclaration
import org.jetbrains.kotlin.fir.declarations.FirFile
import org.jetbrains.kotlin.fir.declarations.FirFunction
import org.jetbrains.kotlin.fir.declarations.FirRegularClass
import org.jetbrains.kotlin.fir.declarations.FirTypeAlias
import org.jetbrains.kotlin.fir.declarations.FirTypeParameterRef
import org.jetbrains.kotlin.fir.expressions.FirGetClassCall
import org.jetbrains.kotlin.fir.expressions.FirResolvedQualifier
import org.jetbrains.kotlin.fir.types.ConeClassLikeType
import org.jetbrains.kotlin.fir.types.FirTypeRef
import org.jetbrains.kotlin.fir.types.classId
import org.jetbrains.kotlin.fir.types.coneTypeOrNull
import org.jetbrains.kotlin.fir.types.hasError
import org.jetbrains.kotlin.fir.visitors.FirVisitorVoid
import java.util.IdentityHashMap

// Which compiled files a partial snapshot also leaves out of the backend (#2205), found from the frontend's FIR.

private fun FirFile.canonical(): String? = sourceFile?.path?.let(::canonicalPath)

/**
 * The files of [files] outside [skip] with an error type in a declaration the backend writes to metadata: a type
 * inferred from a left-out file's unresolved type has no error of its own, and metadata cannot serialize it.
 * Local declarations are not read; a crash in one names its file, which the backend's retry leaves out.
 */
internal fun errorTypedFiles(files: List<FirFile>, skip: Set<String>): Set<String> =
    files.mapNotNullTo(LinkedHashSet()) { file ->
        file.canonical()?.takeIf { it !in skip && file.declarations.any { d -> d.hasErrorType() } }
    }

private fun FirTypeRef?.isError(): Boolean = this?.coneTypeOrNull?.hasError() == true

private fun List<FirTypeParameterRef>.anyErrorBound() = any { p -> p.symbol.resolvedBounds.any { it.isError() } }

private fun FirDeclaration.hasErrorType(): Boolean = when (this) {
    is FirRegularClass -> superTypeRefs.any { it.isError() } || typeParameters.anyErrorBound() ||
        declarations.any { it.hasErrorType() }
    is FirCallableDeclaration -> returnTypeRef.isError() || receiverParameter?.typeRef.isError() ||
        contextParameters.any { it.returnTypeRef.isError() } || typeParameters.anyErrorBound() ||
        (this is FirFunction && valueParameters.any { it.returnTypeRef.isError() })
    is FirTypeAlias -> expandedTypeRef.isError() || typeParameters.anyErrorBound()
    else -> false
}

/**
 * Maps a source element to its file among [files] (canonical path): a light-tree element by its file's tree, a PSI
 * one by its containing file. `SourceCodeAnalysisException` carries only the element.
 */
internal fun sourceFileResolver(files: List<FirFile>): (KtSourceElement) -> String? {
    val byTree = IdentityHashMap<Any, String>()
    for (file in files) {
        val path = file.canonical() ?: continue
        (file.source as? KtLightSourceElement)?.let { byTree[it.treeStructure] = path }
    }
    return { source ->
        when (source) {
            is KtLightSourceElement -> byTree[source.treeStructure]
            is KtPsiSourceElement -> source.psi.containingFile?.virtualFile?.path?.let(::canonicalPath)
            else -> null
        }
    }
}

/** The lookups other files make to reach [file]'s declarations: its top-level names, and every class's scope. */
private fun lookupKeys(file: FirFile, syms: MutableSet<Sym>, scopes: MutableSet<String>) {
    val pkg = file.packageDirective.packageFqName.asString()
    fun visitClass(c: FirRegularClass) {
        scopes += c.symbol.classId.asSingleFqName().asString()
        for (member in c.declarations) if (member is FirRegularClass) visitClass(member)
    }
    for (d in file.declarations) when (d) {
        is FirRegularClass -> { syms += Sym(pkg, d.name.asString()); visitClass(d) }
        is FirCallableDeclaration -> d.symbol.callableId?.let { syms += Sym(pkg, it.callableName.asString()) }
        is FirTypeAlias -> syms += Sym(pkg, d.name.asString())
        else -> {}
    }
}

/**
 * The classes (fully qualified names) that [file]'s classes name in their resolved supertypes, which include the ones
 * a compiler plugin generates, and in the class arguments of their class-level annotations. A plugin that finds a
 * class through a predicate and adds it as a supertype records no frontend lookup of it.
 */
private fun classRefs(file: FirFile): Set<String> {
    val refs = HashSet<String>()
    val classLiterals = object : FirVisitorVoid() {
        override fun visitElement(element: FirElement) = element.acceptChildren(this, null)
        override fun visitGetClassCall(getClassCall: FirGetClassCall) {
            val qualifier = getClassCall.argument as? FirResolvedQualifier
            qualifier?.qualifierSymbol?.classId?.let { refs += it.asSingleFqName().asString() }
        }
    }
    fun visitClass(c: FirRegularClass) {
        for (t in c.superTypeRefs) {
            (t.coneTypeOrNull as? ConeClassLikeType)?.classId?.let { refs += it.asSingleFqName().asString() }
        }
        for (a in c.annotations) a.argumentMapping.mapping.values.forEach { it.accept(classLiterals, null) }
        for (member in c.declarations) if (member is FirRegularClass) visitClass(member)
    }
    for (d in file.declarations) if (d is FirRegularClass) visitClass(d)
    return refs
}

/**
 * [leftOut] plus every compiled file that refers to a declaration of a file in the set, repeated until nothing is
 * added. A file refers to one when the frontend's [lookups] record it, which covers the nested declarations a compiler
 * plugin generates in a class it looks up, or when [classRefs] names the class.
 *
 * A compiler plugin whose IR reaches a declaration in any other way, for example by looking a class up by name in
 * IR, is not followed: the retry then crashes again and the snapshot is dropped.
 */
internal fun referenceClosure(files: List<FirFile>, leftOut: Set<String>, lookups: Map<String, Set<Sym>>): Set<String> {
    val byPath = files.mapNotNull { f -> f.canonical()?.let { it to f } }.toMap()
    val index = LookupIndex()
    for ((file, syms) in lookups) if (file in byPath && file !in leftOut) index.update(file, syms)
    val refs = HashMap<String, Set<String>>()
    for ((path, file) in byPath) {
        if (path !in leftOut) classRefs(file).takeIf { it.isNotEmpty() }?.let { refs[path] = it }
    }
    val result = LinkedHashSet(leftOut)
    var frontier: Set<String> = leftOut
    while (frontier.isNotEmpty()) {
        val syms = HashSet<Sym>()
        val scopes = HashSet<String>()
        for (path in frontier) byPath[path]?.let { lookupKeys(it, syms, scopes) }
        val referring = refs.filterValues { names -> names.any { it in scopes } }.keys
        val added = (index.dependents(syms, scopes) + referring) - result
        result += added
        for (path in added) { index.remove(path); refs.remove(path) }
        frontier = added
    }
    return result
}
