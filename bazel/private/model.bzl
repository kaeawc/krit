"""The krit model of a Bazel target: what krit's FIR checker and type oracle compile it with.

krit reads the same JSON schema as the model krit-gradle-plugin exports
(internal/gradlemodel in the krit repository), so a Bazel target becomes one
project with one source set.
"""

load("@rules_java//java/common:java_info.bzl", "JavaInfo")
load(":android.bzl", "android_inputs")
load(":kotlin.bzl", "kotlin_settings")

# Schema 2 is the first with Kotlin compiler settings; krit accepts 1 and 2.
_SCHEMA = 2

def compile_classpath(target, include_own = False):
    """Returns the jars a target's own compilation sees, as a depset.

    That is JavaInfo.transitive_compile_time_jars: the deps' (and their
    exports') compile jars, which are header or ABI jars where the rules make
    them, and for rules_kotlin targets the Kotlin stdlib the toolchain adds.
    The target's own outputs are dropped unless include_own is set: krit
    analyzes its sources, so its own jar would declare every type twice.

    Args:
      target: a Target; one without JavaInfo has an empty classpath.
      include_own: keep the target's own compile jars (for a dependency).

    Returns:
      depset of File.
    """
    if JavaInfo not in target:
        return depset()
    info = target[JavaInfo]
    if include_own:
        return info.transitive_compile_time_jars
    own = {}
    for output in info.java_outputs:
        for jar in [output.class_jar, output.compile_jar]:
            if jar:
                own[jar] = True
    return depset([
        jar
        for jar in info.transitive_compile_time_jars.to_list()
        if jar not in own
    ])

def associate_jars(rule_attr):
    """Returns the class jars of a target's `associates`, and the compile jars they replace.

    rules_kotlin compiles a target with `associates` against each associate's
    full class jar and passes it as `-Xfriend-paths`, so the target sees the
    associate's `internal` declarations. Its ABI jar may have them removed
    (`experimental_treat_internal_as_private_in_abi_jars`), so the class jar
    replaces the ABI jar on krit's classpath too.

    Args:
      rule_attr: ctx.rule.attr of the analyzed target; a rule without
        `associates` (not rules_kotlin) has none.

    Returns:
      struct(class_jars, compile_jars): class_jars a list of File in
      `associates` order, compile_jars a dict of the associates' own compile
      jars (File to True).
    """
    class_jars = []
    compile_jars = {}
    for associate in getattr(rule_attr, "associates", None) or []:
        if JavaInfo not in associate:
            continue
        for output in associate[JavaInfo].java_outputs:
            if output.class_jar and output.class_jar not in class_jars:
                class_jars.append(output.class_jar)
            if output.compile_jar:
                compile_jars[output.compile_jar] = True
    return struct(class_jars = class_jars, compile_jars = compile_jars)

def with_associates(classpath, associates):
    """Returns classpath with each associate compile jar replaced by the associates' class jars.

    Args:
      classpath: depset of File.
      associates: an associate_jars struct.

    Returns:
      depset of File, in classpath order; the class jars take the place of
      the first associate compile jar, or come last when there is none.
    """
    if not associates.class_jars:
        return classpath
    out = []
    placed = False
    for jar in classpath.to_list():
        if jar in associates.compile_jars:
            if not placed:
                out.extend(associates.class_jars)
                placed = True
            continue
        out.append(jar)
    if not placed:
        out.extend(associates.class_jars)
    return depset(out)

def label_name(label):
    """Returns a label as //pkg:name (main repository) or @repo//pkg:name."""

    # "//pkg:name" for the main repository, "@repo//pkg:name" otherwise; never
    # the canonical "@@" form, which varies with the module graph.
    repo = "@" + label.repo_name if label.repo_name else ""
    return "%s//%s:%s" % (repo, label.package, label.name)

def project_labels(rule_attr, attrs):
    """Returns the sorted labels of the main-repository JVM targets in a rule's attrs.

    Args:
      rule_attr: ctx.rule.attr of the analyzed target.
      attrs: attribute names, such as ["deps", "exports", "associates"].

    Returns:
      list of string, as label_name writes them.
    """
    labels = {}
    for attr in attrs:
        for dep in getattr(rule_attr, attr, None) or []:
            if type(dep) == "Target" and JavaInfo in dep and not dep.label.workspace_root:
                labels[label_name(dep.label)] = True
    return sorted(labels.keys())

_EDGE_ATTRS = ["deps", "exports", "associates"]

KritExportsInfo = provider(
    doc = "A target's label and those of the targets it exports, transitively: what a dependent compiles against through it.",
    fields = {
        "labels": "depset of string: the main-repository JVM targets, as label_name writes them",
    },
)

def _krit_exports_aspect_impl(target, ctx):
    own = []
    if JavaInfo in target and not target.label.workspace_root:
        own = [label_name(target.label)]
    exports = [
        dep[KritExportsInfo].labels
        for dep in getattr(ctx.rule.attr, "exports", None) or []
        if type(dep) == "Target" and KritExportsInfo in dep
    ]
    return [KritExportsInfo(labels = depset(own, transitive = exports))]

# Analysis only: it registers no actions, so applying it to a target's deps
# runs nothing on them. It follows deps and associates too, only so that it
# reaches the targets whose exports it then follows.
krit_exports_aspect = aspect(
    implementation = _krit_exports_aspect_impl,
    attr_aspects = _EDGE_ATTRS,
    doc = "Provides KritExportsInfo: each JVM target's label and its exports', transitively.",
)

def module_graph_edges(target, rule_attr):
    """Returns the edges of a target in a --module-graph-model file.

    They are its main-repository JVM `deps`, `exports` and `associates` and
    what those export, transitively, from krit_exports_aspect (which the
    calling aspect must require). Both krit_aspect and krit_project_report
    use this, so a target has the same edges in both. They are labels of JVM
    targets, the graph's nodes: the owners of a dependency's compile jars
    would add the proto_library behind a java_proto_library, which is no
    module, and miss an exports-only target, which has no jar.

    Args:
      target: the analyzed Target; it is not its own edge.
      rule_attr: ctx.rule.attr of the analyzed target.

    Returns:
      sorted list of string, as label_name writes them.
    """
    edges = {}
    for attr in _EDGE_ATTRS:
        for dep in getattr(rule_attr, attr, None) or []:
            if type(dep) == "Target" and KritExportsInfo in dep:
                for label in dep[KritExportsInfo].labels.to_list():
                    edges[label] = True
    edges.pop(label_name(target.label), None)
    return sorted(edges.keys())

def build_file(ctx):
    """Returns the path of the analyzed target's BUILD file, relative to the execroot, or None.

    Module-level findings, such as LayerDependencyViolation's, are reported
    at it; the action does not read it. Without ctx.build_file_path the
    model leaves it out, and krit finds BUILD.bazel or BUILD in the package.
    """
    return getattr(ctx, "build_file_path", None) or None

def module_graph_project(label, testonly, srcs, project_deps, exports, build_file = None):
    """Returns one target of a --module-graph-model file, as JSON.

    krit's module-aware rules read the file (internal/module/model_graph.go):
    the target is one module, with its own files and the targets it depends on.

    Args:
      label: the target's Label.
      testonly: whether the target is testonly; its edges are test edges.
      srcs: list of File, the target's own sources.
      project_deps: list of string, the labels of the targets it depends on.
      exports: list of string, the labels of the targets it exports.
      build_file: the path of the target's BUILD file, where krit reports
        module-level findings; None leaves it out.

    Returns:
      string.
    """
    project = {
        "path": label_name(label),
        "dir": label.package or ".",
        "sourceSets": [{
            "name": label_name(label),
            "kind": "test" if testonly else "main",
            "sourceFiles": sorted([f.path for f in srcs]),
            "projectDeps": project_deps,
            "exports": exports,
        }],
    }
    if build_file:
        project["buildFile"] = build_file
    return json.encode(project)

def module_graph_json(projects):
    """Returns a --module-graph-model file of module_graph_project entries."""
    return '{"schema": 2, "projects": [' + ", ".join(sorted(projects)) + "]}\n"

def krit_source_set(
        label,
        classpath,
        generated_source_jars = [],
        kind = "main",
        kotlin = None,
        jvm_target = "",
        platform = "jvm",
        boot_classpath = [],
        generated_classpath = [],
        friend_paths = []):
    """Returns one source set of a krit model: one Bazel target.

    Args:
      label: Label of the target; it names the source set.
      classpath: list of jar paths, relative to the directory krit runs in.
      generated_source_jars: list of .srcjar paths compiled as generated
        context and never reported on.
      kind: "main" or "test".
      kotlin: the target's Kotlin compiler settings (the model's `kotlin`
        object, see kotlin.bzl), or None.
      jvm_target: the JVM target, e.g. "17".
      platform: "jvm" or "android".
      boot_classpath: list of boot classpath jar paths (android.jar).
      generated_classpath: list of generated class jar paths (R jars).
      friend_paths: list of jar paths whose `internal` declarations the
        target may use: its `associates`' class jars.

    Returns:
      A dict in the model's sourceSets schema.
    """
    source_set = {
        "name": label_name(label),
        "kind": kind,
        "platform": platform,
        "variant": "",
        "sourceDirs": [],
        "generatedSourceDirs": [],
        "generatedSourceJars": generated_source_jars,
        "classpath": classpath,
        "generatedClasspath": generated_classpath,
        "bootClasspath": boot_classpath,
        "projectDeps": [],
        "jvmTarget": jvm_target,
    }
    if friend_paths:
        source_set["friendPaths"] = friend_paths
    if kotlin != None:
        source_set["kotlin"] = kotlin
    return source_set

def krit_model_json(label, source_sets):
    """Renders a one-project krit model.

    Args:
      label: Label of the rule or target the model is for; it names the
        project.
      source_sets: list of krit_source_set dicts.

    Returns:
      The model file's JSON text.
    """
    return json.encode_indent({
        "schema": _SCHEMA,
        "projects": [{
            "path": label_name(label),
            "dir": ".",
            "sourceSets": source_sets,
        }],
    }, indent = "  ") + "\n"

def target_source_set(ctx, target, path, srcjars = [], classpath = None):
    """Describes what one target compiles with, for krit's model.

    Args:
      ctx: aspect context (its toolchains include kotlin.bzl's KT_TOOLCHAIN).
      target: the analyzed target.
      path: function from File to the path krit sees (File.path in an
        action, File.short_path in runfiles).
      srcjars: the target's own .srcjar sources.
      classpath: depset of jars; defaults to compile_classpath(target). The
        class jars of the target's `associates` replace their compile jars in
        it, and are the source set's friend paths.

    Returns:
      struct(source_set, inputs, android): the krit_source_set dict, a
      depset of the files it names, and the target's android_inputs.
    """
    if classpath == None:
        classpath = compile_classpath(target)
    associates = associate_jars(ctx.rule.attr)
    classpath = with_associates(classpath, associates)
    kotlin = kotlin_settings(ctx, target)
    android = android_inputs(ctx, target)
    generated = srcjars + kotlin.generated_source_jars
    settings = None
    if kotlin.kotlin != None:
        settings = dict(kotlin.kotlin)
        settings["compilerPluginClasspath"] = [path(f) for f in kotlin.plugin_jars.to_list()]
    source_set = krit_source_set(
        label = target.label,
        classpath = [path(f) for f in classpath.to_list()],
        generated_source_jars = [path(f) for f in generated],
        kind = "test" if getattr(ctx.rule.attr, "testonly", False) else "main",
        kotlin = settings,
        jvm_target = kotlin.jvm_target,
        platform = "android" if android.is_android else "jvm",
        boot_classpath = [path(f) for f in android.boot_classpath],
        generated_classpath = [path(f) for f in android.r_jars.to_list()],
        friend_paths = [path(f) for f in associates.class_jars],
    )
    return struct(
        source_set = source_set,
        inputs = depset(
            generated + android.boot_classpath,
            transitive = [classpath, kotlin.plugin_jars, android.r_jars],
        ),
        android = android,
    )
