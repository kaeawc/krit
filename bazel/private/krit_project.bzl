"""krit_project_report: krit's project-scope rules over a whole Bazel build.

krit classifies every rule as `file` scope (its findings for a file depend
only on that file and type information) or `project` scope (cross-file and
module rules such as DeadCode, rules over all parsed files, Android manifest
and resource rules); `krit --list-rules --format json` reports it. A
per-target krit_aspect action sees one target, so it runs only the file
rules (`--@krit//:scope=file`, the default): a project rule there would call
a declaration unused when its only caller is in another target.
krit_project_report runs the project rules once, over every source of its
targets and their dependencies in the main repository:

    load("@krit//:defs.bzl", "krit_project_report")

    krit_project_report(
        name = "krit_project",
        deps = ["//app:binary"],
    )

Module-aware rules such as ModuleDeadCode run over the Bazel target graph:
each main-repository JVM target is one module, and the rule writes the
targets, their sources, deps and exports to a file it passes with
--module-graph-model, since the action sees no BUILD files.
ModuleDependencyCycle stays off for Bazel graphs (#1067): Bazel rejects
target cycles itself.

The action is Go-only (no JVM) unless it loads Kotlin custom rules, and
cacheable: Bazel re-runs it when one of the collected sources, manifests,
resources, the config, a custom rule jar or the targets' deps change. With
custom rules it also gets a krit model (--gradle-model) with each target as
its own project and its deps' header jars as its classpath, so a
NEEDS_RESOLVER rule resolves a dependency's types.
"""

load("@bazel_skylib//rules:common_settings.bzl", "BuildSettingInfo")
load("@rules_java//java/common:java_common.bzl", "java_common")
load("@rules_java//java/common:java_info.bzl", "JavaInfo")
load(":android.bzl", "krit_android_sdk_aspect", "resource_dirs_build_file", "sdk_level_args")
load(":custom_rules.bzl", "custom_rule_jars", "custom_rule_jars_arg")
load(":kotlin.bzl", "KT_TOOLCHAIN")
load(":model.bzl", "build_file", "krit_exports_aspect", "krit_projects_model_json", "label_name", "module_graph_edges", "module_graph_json", "module_graph_project", "project_labels", "render_source_set", "target_model_parts")
load(":toolchain.bzl", "KRIT_TOOLCHAIN_TYPE")

_SOURCE_EXTENSIONS = ["kt", "kts", "java"]

_KritProjectSourcesInfo = provider(
    doc = "A target's and its main-repository dependencies' sources, manifests and resources.",
    fields = {
        "srcs": "depset of File",
        "manifests": "depset of File",
        "resources": "depset of File",
        "projects": "depset of string: one krit model project (JSON) per main-repository JVM target",
        "models": "depset of struct(parts, srcs, project_deps): what each main-repository JVM target compiles with, rendered only when custom rules load",
    },
)

_DEP_ATTRS = ["deps", "exports", "runtime_deps", "associates", "srcs"]

def _project_sources_aspect_impl(target, ctx):
    srcs, manifests, resources, projects, models = [], [], [], [], []

    # Only the main repository's own sources: external repositories are
    # dependencies, not part of the project.
    if not target.label.workspace_root:
        if hasattr(ctx.rule.files, "srcs"):
            srcs = [f for f in ctx.rule.files.srcs if f.is_source and f.extension in _SOURCE_EXTENSIONS]
        manifest = getattr(ctx.rule.file, "manifest", None)
        if manifest and manifest.is_source:
            manifests = [manifest]
        resources = [f for f in getattr(ctx.rule.files, "resource_files", []) if f.is_source]

        # The target in the module graph model, so krit has the Bazel target
        # graph that the action's missing BUILD files would give it (#1694).
        # A target with no sources (an exports-only facade) is a node too, so
        # the edges through it hold. projectDeps are krit_aspect's edges for
        # the target (module_graph_edges); exports alone are the targets a
        # dependent compiles against through this one.
        if JavaInfo in target:
            edges = module_graph_edges(target, ctx.rule.attr)
            projects = [module_graph_project(
                target.label,
                testonly = getattr(ctx.rule.attr, "testonly", False),
                srcs = srcs,
                project_deps = edges,
                exports = project_labels(ctx.rule.attr, ["exports"]),
                build_file = build_file(ctx),
            )]

        # The compile classpath of a target with sources krit scans, for
        # custom rules (#2302). One with none compiles nothing in the action.
        if JavaInfo in target and srcs:
            srcjars = [f for f in getattr(ctx.rule.files, "srcs", []) if f.extension == "srcjar"]
            models = [struct(
                parts = target_model_parts(ctx, target, srcjars = srcjars),
                srcs = tuple([f.path for f in srcs]),
                project_deps = tuple(edges),
            )]
    deps = []
    for attr in _DEP_ATTRS:
        for dep in getattr(ctx.rule.attr, attr, None) or []:
            if type(dep) == "Target" and _KritProjectSourcesInfo in dep:
                deps.append(dep[_KritProjectSourcesInfo])
    return [_KritProjectSourcesInfo(
        srcs = depset(srcs, transitive = [d.srcs for d in deps]),
        manifests = depset(manifests, transitive = [d.manifests for d in deps]),
        resources = depset(resources, transitive = [d.resources for d in deps]),
        projects = depset(projects, transitive = [d.projects for d in deps]),
        models = depset(models, transitive = [d.models for d in deps]),
    )]

_project_sources_aspect = aspect(
    implementation = _project_sources_aspect_impl,
    attr_aspects = _DEP_ATTRS,
    toolchains = [KT_TOOLCHAIN],
    requires = [krit_android_sdk_aspect, krit_exports_aspect],
    doc = "Collects the main-repository sources, manifests and resources of a target and its dependencies.",
)

def _exec_path(f):
    return f.path

def _custom_rules_model(models):
    """The krit model of the targets with sources, for --gradle-model: one project and source set each.

    It is the shape krit-gradle-plugin exports, so krit gives custom rules
    the compile classpath of the target a file belongs to, as under Gradle.
    Every project's dir is ".": krit drops a project whose dir is missing,
    and an action's sandbox has a package's directory only when one of the
    action's inputs is in it.

    Returns:
      struct(json, inputs): the model file's text and a depset of the files
      it names.
    """
    projects, inputs = [], []
    for model in models:
        rendered = render_source_set(model.parts, _exec_path)
        source_set = dict(rendered.source_set)
        source_set["sourceFiles"] = sorted(model.srcs)
        source_set["projectDeps"] = list(model.project_deps)
        projects.append({
            "path": label_name(model.parts.label),
            "dir": ".",
            "sourceSets": [source_set],
        })
        inputs.append(rendered.inputs)
    return struct(
        json = krit_projects_model_json(projects),
        inputs = depset(transitive = inputs),
    )

_VALIDATE = """\
set -euo pipefail
if [ "$(cat "$1")" != 0 ]; then
  echo "krit reported project findings in $3:" >&2
  cat "$2" >&2
  exit 1
fi
: > "$4"
"""

def _krit_project_report_impl(ctx):
    infos = [d[_KritProjectSourcesInfo] for d in ctx.attr.deps]
    srcs = depset(transitive = [i.srcs for i in infos]).to_list()
    manifests = depset(transitive = [i.manifests for i in infos]).to_list()
    resources = depset(transitive = [i.resources for i in infos]).to_list()
    projects = depset(transitive = [i.projects for i in infos]).to_list()
    extra = ctx.files.srcs
    if not srcs and not manifests and not resources and not extra:
        fail("krit_project_report %s: no sources, manifests or resources in deps" % ctx.label)

    sarif = ctx.actions.declare_file(ctx.label.name + ".krit.sarif")
    plain = ctx.actions.declare_file(ctx.label.name + ".krit.txt")
    status = ctx.actions.declare_file(ctx.label.name + ".krit.status")
    scan = srcs + manifests + extra
    inputs = srcs + manifests + resources + extra
    if resources:
        build_file = ctx.actions.declare_file(ctx.label.name + ".krit-project/BUILD.bazel")
        ctx.actions.write(
            output = build_file,
            content = resource_dirs_build_file(build_file.path, resources, path = lambda f: f.path),
        )
        scan.append(build_file)
        inputs.append(build_file)
    model = None
    if projects:
        model = ctx.actions.declare_file(ctx.label.name + ".krit-project/module-graph.json")
        ctx.actions.write(
            output = model,
            content = module_graph_json(projects),
        )
        inputs.append(model)

    # `krit bazel-worker` runs one krit scan from a param file, with
    # scratch per-user state and, without a JAVA_HOME, no JVM (see
    # internal/cli/bazelworker); krit's exit 1 (findings) is recorded in the
    # status file, not a failure. A whole project's file list can be long.
    args = ctx.actions.args()
    args.use_param_file("@%s", use_always = True)
    args.set_param_file_format("multiline")
    args.add("--status-file", status)
    args.add_all([
        "--no-daemon",
        "--no-cache",
        "--no-fir",
        "--no-type-oracle",
        "--reproducible",
        "--only-scope",
        "project",
        "--base-path",
        ".",
        "--report",
        "sarif=" + sarif.path,
        "--report",
        "plain=" + plain.path,
    ])
    if model:
        # Module-aware rules read the target graph from it.
        args.add("--module-graph-model", model)
    if ctx.file.config:
        args.add("--config", ctx.file.config)
        inputs.append(ctx.file.config)
    elif ctx.files._config:
        args.add("--config", ctx.files._config[0])
        inputs += ctx.files._config
    if ctx.file.baseline:
        args.add("--baseline", ctx.file.baseline)
        inputs.append(ctx.file.baseline)
    args.add_all(sdk_level_args(
        ctx.attr._min_sdk[BuildSettingInfo].value,
        ctx.attr._target_sdk[BuildSettingInfo].value,
    ))

    # Kotlin custom rules: the attribute's, else _custom_rules, which is
    # --@krit//:custom_rules unless the macro was given custom_rules = [].
    # With --only-scope project krit runs only those declaring
    # NEEDS_CROSS_FILE or NEEDS_MODULE_INDEX; krit_aspect runs the others.
    # They run in krit-fir, so the action then needs its jar and a JDK.
    env = {"LC_ALL": "C.UTF-8"}
    transitive = []
    rule_jars = custom_rule_jars(ctx.attr.custom_rules or [ctx.attr._custom_rules], ctx.label)
    if rule_jars:
        args.add_all(custom_rule_jars_arg(rule_jars))
        inputs += rule_jars
        fir_jars = ctx.files._krit_fir_jar
        runtime = ctx.attr._java_runtime
        if len(fir_jars) != 1 or java_common.JavaRuntimeInfo not in runtime:
            fail("krit_project_report %s: custom rules need the krit-fir jar and a Java runtime" % ctx.label)
        fir_jar = fir_jars[0]
        runtime = runtime[java_common.JavaRuntimeInfo]
        env["KRIT_FIR_JAR"] = fir_jar.path
        env["JAVA_HOME"] = runtime.java_home
        inputs.append(fir_jar)
        transitive.append(runtime.files)

        # Each target's compile classpath (its deps' header jars), so a
        # NEEDS_RESOLVER rule resolves a dependency's types (#2302).
        models = depset(transitive = [i.models for i in infos]).to_list()
        if models:
            classpath = _custom_rules_model(models)
            gradle_model = ctx.actions.declare_file(ctx.label.name + ".krit-project/model/model.json")
            ctx.actions.write(output = gradle_model, content = classpath.json)
            args.add("--gradle-model", gradle_model.dirname)
            inputs.append(gradle_model)
            transitive.append(classpath.inputs)
    args.add("--")
    args.add_all(scan)

    ctx.actions.run(
        executable = ctx.toolchains[KRIT_TOOLCHAIN_TYPE].krit,
        arguments = ["bazel-worker", args],
        inputs = depset(inputs, transitive = transitive),
        outputs = [sarif, plain, status],
        mnemonic = "KritProject",
        progress_message = "Running krit's project rules for %{label}",
        env = env,
    )

    groups = {}
    fail_on_findings = ctx.attr.fail_on_findings
    if fail_on_findings == "auto":
        fail_on_findings = "true" if ctx.attr._fail_on_findings[BuildSettingInfo].value else "false"
    if fail_on_findings == "true":
        ok = ctx.actions.declare_file(ctx.label.name + ".krit.ok")
        ctx.actions.run_shell(
            command = _VALIDATE,
            arguments = [status.path, plain.path, str(ctx.label), ok.path],
            inputs = [status, plain],
            outputs = [ok],
            mnemonic = "KritValidate",
            progress_message = "Checking krit's project findings for %{label}",
        )
        groups["_validation"] = depset([ok])
    return [
        DefaultInfo(files = depset([sarif, plain])),
        OutputGroupInfo(krit = depset([sarif, plain]), **groups),
    ]

_ATTRS = {
    "deps": attr.label_list(
        aspects = [_project_sources_aspect],
        doc = "Top-level targets (binaries, tests, libraries) whose transitive main-repository sources form the project.",
    ),
    "srcs": attr.label_list(
        allow_files = True,
        doc = "Extra files to scan, e.g. Gradle files or other sources outside the deps' graph.",
    ),
    "config": attr.label(
        allow_single_file = True,
        doc = "krit.yml (--config); defaults to --@krit//:config.",
    ),
    "baseline": attr.label(
        allow_single_file = True,
        doc = "Baseline file of known findings to suppress (--baseline).",
    ),
    "fail_on_findings": attr.string(
        default = "auto",
        values = ["auto", "true", "false"],
        doc = "Fail the build through a validation action when krit reports findings; auto follows --@krit//:fail_on_findings.",
    ),
    "custom_rules": attr.label_list(
        allow_files = [".jar"],
        doc = "Kotlin custom rules (krit-rule-api) to load (--custom-rule-jars); defaults to --@krit//:custom_rules.",
    ),
    "_config": attr.label(
        default = Label("//:config"),
        allow_files = True,
    ),
    "_custom_rules": attr.label(
        default = Label("//:custom_rules"),
        allow_files = True,
    ),
    "_fail_on_findings": attr.label(
        default = Label("//:fail_on_findings"),
        providers = [BuildSettingInfo],
    ),
    "_min_sdk": attr.label(
        default = Label("//:min_sdk_version"),
        providers = [BuildSettingInfo],
    ),
    "_target_sdk": attr.label(
        default = Label("//:target_sdk_version"),
        providers = [BuildSettingInfo],
    ),
}

# The krit-fir jar and JDK custom rules run on. The plain variant takes them
# only when --@krit//:custom_rules is set, so a Go-only report fetches
# neither; the macro picks the other variant for a custom_rules attribute.
_krit_project_report = rule(
    implementation = _krit_project_report_impl,
    toolchains = [KRIT_TOOLCHAIN_TYPE],
    attrs = _ATTRS | {
        "_krit_fir_jar": attr.label(
            default = Label("//:custom_rules_fir_jar"),
            allow_files = True,
        ),
        # Target configuration, so the alias reads --@krit//:custom_rules
        # where it was set; the alias gives the exec platform's JDK.
        "_java_runtime": attr.label(
            default = Label("//:custom_rules_java_runtime"),
        ),
    },
)

_krit_project_report_custom_rules = rule(
    implementation = _krit_project_report_impl,
    toolchains = [KRIT_TOOLCHAIN_TYPE],
    attrs = _ATTRS | {
        "_krit_fir_jar": attr.label(
            default = Label("//:krit_fir_jar"),
            allow_single_file = [".jar"],
        ),
        "_java_runtime": attr.label(
            default = Label("@bazel_tools//tools/jdk:current_java_runtime"),
            cfg = "exec",
            providers = [java_common.JavaRuntimeInfo],
        ),
    },
)

# custom_rules = []: loads no custom rules, whatever --@krit//:custom_rules is.
_krit_project_report_no_custom_rules = rule(
    implementation = _krit_project_report_impl,
    toolchains = [KRIT_TOOLCHAIN_TYPE],
    attrs = _ATTRS | {
        "_custom_rules": attr.label(
            default = Label("//:no_file"),
            allow_files = True,
        ),
        "_krit_fir_jar": attr.label(
            default = Label("//:no_file"),
            allow_files = True,
        ),
        "_java_runtime": attr.label(
            default = Label("//:no_file"),
        ),
    },
)

def krit_project_report(name, custom_rules = None, **kwargs):
    """Runs krit's project-scope rules over the sources of `deps` and their dependencies.

    Writes `<name>.krit.sarif` and `<name>.krit.txt`. The sources are the
    main repository's `srcs` (`.kt`, `.kts`, `.java`), `manifest` and
    `resource_files` of `deps` and of everything they depend on through
    `deps`, `exports`, `runtime_deps` and `associates`. Use it next to
    krit_aspect, whose per-target actions run the file-scope rules.

    `custom_rules` (or `--@krit//:custom_rules` when it is omitted) loads
    Kotlin custom rules; this action runs those declaring `NEEDS_CROSS_FILE`
    or `NEEDS_MODULE_INDEX`, with the krit-fir jar and Bazel's Java runtime.
    `custom_rules = []` loads none, even with `--@krit//:custom_rules` set.

    Args:
      name: target name.
      custom_rules: Kotlin custom rule libraries or jars to load; None
        inherits `--@krit//:custom_rules`, and `[]` loads none.
      **kwargs: deps, srcs, config, baseline, fail_on_findings and the
        common attributes.
    """
    if custom_rules == None:
        _krit_project_report(name = name, **kwargs)
    elif custom_rules == []:
        _krit_project_report_no_custom_rules(name = name, **kwargs)
    else:
        _krit_project_report_custom_rules(name = name, custom_rules = custom_rules, **kwargs)
