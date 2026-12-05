"""krit_rules_library: a Kotlin custom rule jar krit loads, built from sources."""

load("@rules_java//java/common:java_info.bzl", "JavaInfo")
load("@rules_kotlin//kotlin:jvm.bzl", "kt_jvm_library")

_JAVA_TOOLCHAIN_TYPE = "@bazel_tools//tools/jdk:toolchain_type"
_SERVICES_PATH = "META-INF/services/dev.jasonpearson.krit.api.KritRule"

# The Gradle plugin's (KritCustomRulePlugin) default severity.
DEFAULT_SEVERITY = "warning"

def _rule_jar_impl(ctx):
    if not ctx.attr.rules:
        fail("%s: rules is empty; list the fully-qualified class of each KritRule" % ctx.label)
    if not ctx.attr.vendor_id:
        fail("%s: vendor_id is empty" % ctx.label)
    if not ctx.attr.sdk_version:
        fail("%s: sdk_version is empty" % ctx.label)
    for value in [ctx.attr.vendor_id, ctx.attr.sdk_version, ctx.attr.default_severity]:
        if "\n" in value or "\r" in value:
            fail("%s: manifest values must be one line: %r" % (ctx.label, value))

    services = ctx.actions.declare_file(ctx.label.name + "_services/" + _SERVICES_PATH)
    ctx.actions.write(services, "".join([r + "\n" for r in ctx.attr.rules]))

    out = ctx.actions.declare_file(ctx.label.name + ".jar")
    java = ctx.toolchains[_JAVA_TOOLCHAIN_TYPE].java
    args = ctx.actions.args()
    args.add("--output", out)
    args.add("--normalize")
    args.add("--exclude_build_data")
    args.add_all("--sources", ctx.attr.library[JavaInfo].runtime_output_jars)
    args.add("--resources", "%s:%s" % (services.path, _SERVICES_PATH))
    args.add_all("--deploy_manifest_lines", [
        "Krit-SDK-Version: " + ctx.attr.sdk_version,
        "Krit-Vendor-Id: " + ctx.attr.vendor_id,
        "Krit-Default-Severity: " + ctx.attr.default_severity,
    ])
    ctx.actions.run(
        outputs = [out],
        inputs = depset([services], transitive = [depset(ctx.attr.library[JavaInfo].runtime_output_jars)]),
        executable = java.single_jar,
        arguments = [args],
        mnemonic = "KritRuleJar",
        progress_message = "Building Krit rule jar %{output}",
    )
    return [
        DefaultInfo(files = depset([out])),
        JavaInfo(output_jar = out, compile_jar = out),
    ]

_rule_jar = rule(
    implementation = _rule_jar_impl,
    attrs = {
        "library": attr.label(mandatory = True, providers = [JavaInfo]),
        "rules": attr.string_list(),
        "vendor_id": attr.string(),
        "sdk_version": attr.string(),
        "default_severity": attr.string(),
    },
    toolchains = [_JAVA_TOOLCHAIN_TYPE],
    provides = [JavaInfo],
)

def krit_rules_library(
        name,
        srcs,
        rules,
        vendor_id,
        sdk_version,
        default_severity = DEFAULT_SEVERITY,
        deps = [],
        **kwargs):
    """Builds a jar of Kotlin custom rules that krit loads.

    The jar holds the compiled `srcs`, the `META-INF/services/dev.jasonpearson.krit.api.KritRule`
    file listing `rules`, and the manifest attributes `Krit-SDK-Version`,
    `Krit-Vendor-Id` and `Krit-Default-Severity`, like the Gradle plugin's
    `kritRuleJar`. Use `:name` in `custom_rules`.

    krit-fir loads the jar in a class loader of its own, so a rule's other
    dependencies must be inside the jar. `deps` is not merged into it: krit
    provides krit-rule-api and the Kotlin stdlib, so depend on krit-rule-api
    from `deps` and nothing else, or bundle the rest yourself.

    Args:
      name: target name; the jar is `name.jar`.
      srcs: Kotlin sources of the rules.
      rules: fully-qualified class names of the KritRule implementations. Must not be empty.
      vendor_id: the rule set's vendor id (`Krit-Vendor-Id`). Must not be empty.
      sdk_version: `Krit-SDK-Version`, the krit-rule-api version the rules compile against
        (the version in `deps`). Required: krit-fir checks it when it loads the jar and
        fails on an incompatible one.
      default_severity: `Krit-Default-Severity`, written as the Gradle plugin does. krit
        does not read it today: a rule without a severity reports a warning.
      deps: dependencies of the sources, krit-rule-api at least.
      **kwargs: `visibility`, `tags` and `testonly` apply to both targets. Any other
        argument (`resources`, `plugins`, `kotlinc_opts`, ...) goes to the
        `kt_jvm_library` that compiles `srcs`.
    """
    common = {k: v for k, v in kwargs.items() if k in ["visibility", "testonly"]}
    tags = list(kwargs.get("tags", []))
    lib_args = dict(common)
    lib_args.update({k: v for k, v in kwargs.items() if k not in ["visibility", "testonly", "tags"]})
    kt_jvm_library(
        name = name + "_lib",
        srcs = srcs,
        deps = deps,
        # krit would otherwise lint the rules with the rules it builds.
        tags = tags + ["no-krit"],
        **lib_args
    )
    _rule_jar(
        name = name,
        library = ":" + name + "_lib",
        rules = rules,
        vendor_id = vendor_id,
        sdk_version = sdk_version,
        default_severity = default_severity,
        tags = tags,
        **common
    )
