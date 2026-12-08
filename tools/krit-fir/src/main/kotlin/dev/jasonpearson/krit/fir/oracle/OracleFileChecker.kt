package dev.jasonpearson.krit.fir.oracle

import dev.jasonpearson.krit.fir.support.identifierAnchor
import org.jetbrains.kotlin.KtRealSourceElementKind
import org.jetbrains.kotlin.diagnostics.DiagnosticReporter
import org.jetbrains.kotlin.fir.analysis.checkers.MppCheckerKind
import org.jetbrains.kotlin.fir.analysis.checkers.context.CheckerContext
import org.jetbrains.kotlin.fir.analysis.checkers.declaration.FirFileChecker
import org.jetbrains.kotlin.fir.declarations.DirectDeclarationsAccess
import org.jetbrains.kotlin.fir.declarations.FirCallableDeclaration
import org.jetbrains.kotlin.fir.declarations.FirFile
import org.jetbrains.kotlin.fir.declarations.FirNamedFunction
import org.jetbrains.kotlin.fir.declarations.FirProperty

/**
 * Records every compiled file's package, so the oracle result has an entry
 * for every file in the compilation, including one that declares no class
 * and makes no call (a typealias or a constant, say). The Go cache relies on
 * that: a krit-fir run must refresh every file's cached facts, and a file
 * missing from the result would keep an entry from an earlier compilation.
 * It also records the file's top-level functions and properties.
 */
internal object OracleFileChecker : FirFileChecker(MppCheckerKind.Common) {
    @OptIn(DirectDeclarationsAccess::class)
    context(context: CheckerContext, reporter: DiagnosticReporter)
    override fun check(declaration: FirFile) {
        val collector = OracleCollectorRegistry.current() ?: return
        val filePath = declaration.sourceFile?.path ?: return
        collector.setPackage(filePath, declaration.packageDirective.packageFqName.asString())
        if (collector.recordDeclarations) recordDeclaredAnnotations(collector, filePath, declaration.declarations, context.session)
        recordTopLevel(collector, filePath, declaration)
    }

    @OptIn(DirectDeclarationsAccess::class)
    private fun recordTopLevel(collector: OracleCollector, filePath: String, file: FirFile) {
        val offsets = collector.offsetsFor(filePath) ?: return
        for (declaration in file.declarations) {
            val payload = when (declaration) {
                is FirNamedFunction -> topLevelPayload(declaration, "function", offsets)
                is FirProperty -> topLevelPayload(declaration, "property", offsets)
                else -> null
            } ?: continue
            collector.addTopLevel(filePath, payload)
        }
    }

    private fun topLevelPayload(
        declaration: FirCallableDeclaration, kind: String, offsets: FileOffsetTable,
    ): TopLevelPayload? {
        val source = declaration.source ?: return null
        if (source.kind !is KtRealSourceElementKind) return null
        val name = identifierAnchor(source) ?: return null
        val id = declaration.symbol.callableId ?: return null
        val signature = calleeSignature(declaration.symbol) ?: return null
        return TopLevelPayload(
            name = id.callableName.asString(),
            kind = kind,
            visibility = declaration.status.visibility.name,
            fqn = id.asSingleFqName().asString(),
            signature = signature,
            nameStartByte = offsets.byteOffsetAt(name.startOffset),
            nameEndByte = offsets.byteOffsetAt(name.endOffset),
        )
    }
}
