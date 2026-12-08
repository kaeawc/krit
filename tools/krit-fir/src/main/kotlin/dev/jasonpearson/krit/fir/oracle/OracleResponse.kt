package dev.jasonpearson.krit.fir.oracle

/**
 * Daemon-response builders for the oracle-style RPC methods (`analyze`,
 * `analyzeAll`, `analyzeFiles`, `analyzeWithDeps`). The wire shape
 * matches the response envelope the Go oracle client (internal/oracle)
 * decodes.
 *
 * Per-file payloads come in as a structured [AnalyzeResult]; the
 * serialization preserves the same JSON shape regardless of how
 * populated the result is. Callers handing [AnalyzeResult.EMPTY] get an
 * envelope shell with empty `files` and `dependencies` maps; callers
 * handing a populated result get the same envelope with the per-file
 * payloads filled in.
 */
object OracleResponse {

    /**
     * Build the envelope for the legacy `analyze` / `analyzeAll` /
     * `analyzeFiles` RPC. Errors carried on [result] are nested inside
     * the `result` object.
     */
    /**
     * Build the one-shot CLI output shape — just the result body, no
     * RPC `{"id":N,"result":...}` envelope, so the Go-side oracle
     * reader parses the `--output` file with the same struct as a
     * daemon `result`.
     */
    fun buildOneShot(result: AnalyzeResult = AnalyzeResult.EMPTY): String {
        val sb = StringBuilder()
        sb.append("{")
        appendResultBody(sb, result)
        if (result.errors.isNotEmpty()) {
            sb.append(""","errors":""")
            appendErrors(sb, result.errors)
        }
        sb.append("}")
        return sb.toString()
    }

    fun buildAnalyze(id: Long, result: AnalyzeResult = AnalyzeResult.EMPTY): String {
        val sb = StringBuilder()
        sb.append("""{"id":""")
        sb.append(id)
        sb.append(""","result":{""")
        appendResultBody(sb, result)
        if (result.errors.isNotEmpty()) {
            sb.append(""","errors":""")
            appendErrors(sb, result.errors)
        }
        sb.append("}}")
        return sb.toString()
    }

    /**
     * Build the flat-envelope response shape used by `analyzeWithDeps`.
     * `result`, `errors`, and `cacheDeps` are siblings rather than nested inside
     * `result`. The `cacheDeps` field carries the per-file dependency
     * closure ([cacheDeps]) so the Go-side cache layer can invalidate
     * entries when one of a file's source dependencies changes; if no
     * tracker data is provided, an empty cacheDeps shell still ships
     * so the Go-side client can detect the new protocol revision.
     */
    fun buildAnalyzeWithDeps(
        id: Long,
        result: AnalyzeResult = AnalyzeResult.EMPTY,
        cacheDeps: CacheDepsView = CacheDepsView.EMPTY,
    ): String {
        val sb = StringBuilder()
        sb.append("""{"id":""")
        sb.append(id)
        sb.append(""","result":{""")
        appendResultBody(sb, result)
        sb.append("}")
        if (result.errors.isNotEmpty()) {
            sb.append(""","errors":""")
            appendErrors(sb, result.errors)
        }
        sb.append(""","cacheDeps":""")
        appendCacheDeps(sb, cacheDeps)
        sb.append("}")
        return sb.toString()
    }

    /**
     * Read-only view over the dependency-closure state needed by the
     * `analyzeWithDeps` response. Decouples the serializer from
     * [`OracleCollector`] / [`DepTracker`] so the response builder
     * stays a pure JSON producer.
     */
    data class CacheDepsView(
        val depPathsByFile: Map<String, Set<String>>,
        val perFileDeps: Map<String, Map<String, ClassPayload>>,
        val crashedFiles: Map<String, String>,
    ) {
        companion object {
            val EMPTY: CacheDepsView = CacheDepsView(emptyMap(), emptyMap(), emptyMap())
        }
    }

    /**
     * The standalone cacheDeps document the one-shot CLI writes to
     * `--cache-deps-out`: the same shape as the `analyzeWithDeps` envelope's
     * `cacheDeps` field.
     */
    fun buildCacheDeps(view: CacheDepsView): String =
        StringBuilder().also { appendCacheDeps(it, view) }.toString()

    private fun appendCacheDeps(sb: StringBuilder, view: CacheDepsView) {
        // "fir-whole-compilation": every krit-fir run reports every file in
        // the compilation, whatever subset was requested
        // (oracle.ApproximationFIRWholeCompilation on the Go side).
        sb.append("""{"version":1,"approximation":"fir-whole-compilation","files":{""")
        val fileKeys = (view.depPathsByFile.keys + view.perFileDeps.keys).toSet()
        var firstFile = true
        for (filePath in fileKeys) {
            if (!firstFile) sb.append(",") else firstFile = false
            sb.append(jsonString(filePath)).append(""":{"depPaths":[""")
            val depPaths = view.depPathsByFile[filePath].orEmpty()
            depPaths.forEachIndexed { i, p ->
                if (i > 0) sb.append(",")
                sb.append(jsonString(p))
            }
            sb.append("""],"perFileDeps":{""")
            val perFile = view.perFileDeps[filePath].orEmpty()
            perFile.entries.forEachIndexed { i, (fqn, cls) ->
                if (i > 0) sb.append(",")
                sb.append(jsonString(fqn)).append(":")
                appendClass(sb, cls)
            }
            sb.append("}}")
        }
        sb.append("""},"crashed":{""")
        view.crashedFiles.entries.forEachIndexed { i, (path, msg) ->
            if (i > 0) sb.append(",")
            sb.append(jsonString(path)).append(":").append(jsonString(msg))
        }
        sb.append("}}")
    }

    private fun appendResultBody(sb: StringBuilder, result: AnalyzeResult) {
        sb.append(""""version":1,""")
        sb.append(""""kotlinVersion":""")
        sb.append(jsonString(KotlinVersion.CURRENT.toString()))
        sb.append(""","files":""")
        appendFiles(sb, result.files)
        sb.append(""","dependencies":""")
        appendDependencies(sb, result.dependencies)
    }

    private fun appendFiles(sb: StringBuilder, files: Map<String, FilePayload>) {
        if (files.isEmpty()) {
            sb.append("{}")
            return
        }
        sb.append("{")
        files.entries.forEachIndexed { i, (path, payload) ->
            if (i > 0) sb.append(",")
            sb.append(jsonString(path))
            sb.append(":")
            appendFilePayload(sb, payload)
        }
        sb.append("}")
    }

    private fun appendFilePayload(sb: StringBuilder, payload: FilePayload) {
        sb.append("{")
        sb.append(""""package":""")
        sb.append(jsonString(payload.packageName))
        sb.append(""","declarations":""")
        appendClassList(sb, payload.declarations)
        sb.append(""","expressions":""")
        appendExpressions(sb, payload.expressions)
        if (payload.diagnostics.isNotEmpty()) {
            sb.append(""","diagnostics":""")
            appendDiagnostics(sb, payload.diagnostics)
        }
        if (payload.topLevel.isNotEmpty()) {
            sb.append(""","topLevel":""")
            appendTopLevel(sb, payload.topLevel)
        }
        sb.append("}")
    }

    private fun appendTopLevel(sb: StringBuilder, declarations: List<TopLevelPayload>) {
        sb.append("[")
        declarations.forEachIndexed { i, d ->
            if (i > 0) sb.append(",")
            sb.append("""{"name":""").append(jsonString(d.name))
            sb.append(""","kind":""").append(jsonString(d.kind))
            sb.append(""","visibility":""").append(jsonString(d.visibility))
            sb.append(""","fqn":""").append(jsonString(d.fqn))
            sb.append(""","signature":""").append(jsonString(d.signature))
            sb.append(""","nameStartByte":""").append(d.nameStartByte)
            sb.append(""","nameEndByte":""").append(d.nameEndByte)
            sb.append("}")
        }
        sb.append("]")
    }

    private fun appendDependencies(sb: StringBuilder, deps: Map<String, ClassPayload>) {
        if (deps.isEmpty()) {
            sb.append("{}")
            return
        }
        sb.append("{")
        deps.entries.forEachIndexed { i, (fqn, cls) ->
            if (i > 0) sb.append(",")
            sb.append(jsonString(fqn))
            sb.append(":")
            appendClass(sb, cls)
        }
        sb.append("}")
    }

    private fun appendClassList(sb: StringBuilder, classes: List<ClassPayload>) {
        sb.append("[")
        classes.forEachIndexed { i, cls ->
            if (i > 0) sb.append(",")
            appendClass(sb, cls)
        }
        sb.append("]")
    }

    private fun appendClass(sb: StringBuilder, cls: ClassPayload) {
        sb.append("{")
        sb.append(""""fqn":""")
        sb.append(jsonString(cls.fqn))
        sb.append(""","kind":""")
        sb.append(jsonString(cls.kind))
        sb.append(""","supertypes":""")
        appendStringList(sb, cls.supertypes)
        sb.append(""","visibility":""")
        sb.append(jsonString(cls.visibility))
        if (cls.isSealed) sb.append(""","isSealed":true""")
        if (cls.isData) sb.append(""","isData":true""")
        if (cls.isOpen) sb.append(""","isOpen":true""")
        if (cls.isAbstract) sb.append(""","isAbstract":true""")
        if (cls.typeParameters.isNotEmpty()) {
            sb.append(""","typeParameters":""")
            appendStringList(sb, cls.typeParameters)
        }
        if (cls.members.isNotEmpty()) {
            sb.append(""","members":""")
            appendMembers(sb, cls.members)
        }
        if (cls.annotations.isNotEmpty()) {
            sb.append(""","annotations":""")
            appendStringList(sb, cls.annotations)
        }
        cls.jarPath?.let {
            sb.append(""","jarPath":""")
            sb.append(jsonString(it))
        }
        sb.append("}")
    }

    private fun appendMembers(sb: StringBuilder, members: List<MemberPayload>) {
        sb.append("[")
        members.forEachIndexed { i, m ->
            if (i > 0) sb.append(",")
            sb.append("{")
            sb.append(""""name":""")
            sb.append(jsonString(m.name))
            sb.append(""","kind":""")
            sb.append(jsonString(m.kind))
            sb.append(""","returnType":""")
            sb.append(jsonString(m.returnType))
            if (m.nullable) sb.append(""","nullable":true""")
            sb.append(""","visibility":""")
            sb.append(jsonString(m.visibility))
            if (m.isOverride) sb.append(""","isOverride":true""")
            if (m.isAbstract) sb.append(""","isAbstract":true""")
            if (m.params.isNotEmpty()) {
                sb.append(""","params":""")
                appendParams(sb, m.params)
            }
            if (m.annotations.isNotEmpty()) {
                sb.append(""","annotations":""")
                appendStringList(sb, m.annotations)
            }
            sb.append("}")
        }
        sb.append("]")
    }

    private fun appendParams(sb: StringBuilder, params: List<ParamPayload>) {
        sb.append("[")
        params.forEachIndexed { i, p ->
            if (i > 0) sb.append(",")
            sb.append("""{"name":""")
            sb.append(jsonString(p.name))
            sb.append(""","type":""")
            sb.append(jsonString(p.type))
            if (p.nullable) sb.append(""","nullable":true""")
            sb.append("}")
        }
        sb.append("]")
    }

    private fun appendExpressions(sb: StringBuilder, expressions: Map<String, ExpressionPayload>) {
        if (expressions.isEmpty()) {
            sb.append("{}")
            return
        }
        sb.append("{")
        expressions.entries.forEachIndexed { i, (key, expr) ->
            if (i > 0) sb.append(",")
            sb.append(jsonString(key))
            sb.append(""":{"type":""")
            sb.append(jsonString(expr.type))
            sb.append(""","nullable":""")
            sb.append(expr.nullable.toString())
            if (expr.endByte > expr.startByte) {
                sb.append(""","startByte":""")
                sb.append(expr.startByte)
                sb.append(""","endByte":""")
                sb.append(expr.endByte)
            }
            expr.callTarget?.let {
                sb.append(""","callTarget":""")
                sb.append(jsonString(it))
            }
            if (expr.callTargetResolved) sb.append(""","callTargetResolved":true""")
            if (expr.callTargetSuspend) sb.append(""","callTargetSuspend":true""")
            appendOptional(sb, "callTargetSignature", expr.callTargetSignature)
            appendOptional(sb, "referenceTarget", expr.referenceTarget)
            appendOptional(sb, "referenceTargetSignature", expr.referenceTargetSignature)
            if (expr.annotations.isNotEmpty()) {
                sb.append(""","annotations":""")
                appendStringList(sb, expr.annotations)
            }
            if (expr.smartCastDeclarations.isNotEmpty()) {
                sb.append(""","smartCastDecls":""")
                appendStringList(sb, expr.smartCastDeclarations)
            }
            sb.append("}")
        }
        sb.append("}")
    }

    private fun appendOptional(sb: StringBuilder, field: String, value: String?) {
        if (value == null) return
        sb.append(",").append(jsonString(field)).append(":").append(jsonString(value))
    }

    private fun appendDiagnostics(sb: StringBuilder, diags: List<DiagnosticPayload>) {
        sb.append("[")
        diags.forEachIndexed { i, d ->
            if (i > 0) sb.append(",")
            sb.append("""{"factoryName":""")
            sb.append(jsonString(d.factoryName))
            sb.append(""","severity":""")
            sb.append(jsonString(d.severity))
            sb.append(""","message":""")
            sb.append(jsonString(d.message))
            sb.append(""","line":""")
            sb.append(d.line)
            sb.append(""","col":""")
            sb.append(d.col)
            if (d.endByte > d.startByte) {
                sb.append(""","startByte":""")
                sb.append(d.startByte)
                sb.append(""","endByte":""")
                sb.append(d.endByte)
            }
            if (d.smartCastDeclarations.isNotEmpty()) {
                sb.append(""","smartCastDecls":""")
                appendStringList(sb, d.smartCastDeclarations)
            }
            sb.append("}")
        }
        sb.append("]")
    }

    private fun appendErrors(sb: StringBuilder, errors: Map<String, String>) {
        sb.append("{")
        errors.entries.forEachIndexed { i, (path, msg) ->
            if (i > 0) sb.append(",")
            sb.append(jsonString(path))
            sb.append(":")
            sb.append(jsonString(msg))
        }
        sb.append("}")
    }

    private fun appendStringList(sb: StringBuilder, items: List<String>) {
        sb.append("[")
        items.forEachIndexed { i, s ->
            if (i > 0) sb.append(",")
            sb.append(jsonString(s))
        }
        sb.append("]")
    }

    private fun jsonString(value: String): String {
        val sb = StringBuilder(value.length + 2)
        sb.append('"')
        for (c in value) {
            when {
                c == '"' -> sb.append("\\\"")
                c == '\\' -> sb.append("\\\\")
                c == '\n' -> sb.append("\\n")
                c == '\r' -> sb.append("\\r")
                c == '\t' -> sb.append("\\t")
                c.code < 0x20 -> sb.append("\\u%04x".format(c.code))
                else -> sb.append(c)
            }
        }
        sb.append('"')
        return sb.toString()
    }
}
