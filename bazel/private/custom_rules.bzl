"""Kotlin custom rule jars (krit-rule-api) for krit's Bazel actions."""

load("@rules_java//java/common:java_common.bzl", "java_common")
load("@rules_java//java/common:java_info.bzl", "JavaInfo")
load(":toolchain.bzl", "KRIT_TOOLCHAIN_TYPE")

_NO_FILE = Label("//:no_file")

def custom_rule_jars(targets, owner):
    """Returns the rule jars of targets, for krit's --custom-rule-jars.

    A JavaInfo target (kt_jvm_library, java_library, java_import) gives its
    own runtime jars, not its dependencies': krit-fir loads each jar in a
    class loader of its own whose parent provides krit-rule-api, the Kotlin
    stdlib and the Kotlin compiler, so a rule's other dependencies must be
    inside its jar. Any other target (a filegroup, a `_deploy.jar`) gives its
    `.jar` files.

    Args:
      targets: the custom_rules targets.
      owner: label of the rule or aspect that asked, for errors.

    Returns:
      list of File, without duplicates, in the targets' order.
    """
    jars = []
    for target in targets:
        if target.label == _NO_FILE:
            # The unset --@krit//:custom_rules.
            continue
        if JavaInfo in target:
            found = target[JavaInfo].runtime_output_jars
        else:
            found = [f for f in target[DefaultInfo].files.to_list() if f.extension == "jar"]
        if not found:
            fail("%s: custom rules %s provide no .jar" % (owner, target.label))
        for jar in found:
            if jar not in jars:
                jars.append(jar)
    return jars

def custom_rule_jars_arg(jars, path = None):
    """Returns krit's --custom-rule-jars flag for jars, or [] when there are none.

    Args:
      jars: the rule jars.
      path: function from File to the path krit sees; File.path by default.

    Returns:
      list of string.
    """
    if not jars:
        return []
    return ["--custom-rule-jars", ",".join([path(j) if path else j.path for j in jars])]

def _exec_java_runtime_impl(ctx):
    runtime = ctx.attr._runtime
    return [runtime[java_common.JavaRuntimeInfo], runtime[DefaultInfo]]

# The execution platform's Java runtime, depended on from the target
# configuration. A select on --@krit//:custom_rules then reads the flag in
# the target configuration: Starlark flags need not reach the exec one.
# The krit toolchain makes Bazel pick krit_project_report's execution
# platform, so the JDK runs where its action does.
exec_java_runtime = rule(
    implementation = _exec_java_runtime_impl,
    toolchains = [KRIT_TOOLCHAIN_TYPE],
    attrs = {
        "_runtime": attr.label(
            default = Label("@bazel_tools//tools/jdk:current_java_runtime"),
            cfg = "exec",
            providers = [java_common.JavaRuntimeInfo],
        ),
    },
)
