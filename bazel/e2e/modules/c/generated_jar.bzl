"""generated_jar: a JVM target whose jar another target builds."""

load("@rules_java//java/common:java_info.bzl", "JavaInfo")

def _generated_jar_impl(ctx):
    return [JavaInfo(output_jar = ctx.file.jar, compile_jar = ctx.file.jar)]

generated_jar = rule(
    implementation = _generated_jar_impl,
    attrs = {"jar": attr.label(allow_single_file = [".jar"], mandatory = True)},
)
