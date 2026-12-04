"""Builds a target with --@krit//:custom_rules: a test over its krit_aspect reports, or its files."""

load("@krit//:defs.bzl", "KritReportInfo", "krit_aspect")

_CUSTOM_RULES = str(Label("@krit//:custom_rules"))
_FIR = str(Label("@krit//:fir"))

def _custom_rules_transition_impl(settings, attr):
    return {
        _CUSTOM_RULES: str(attr.custom_rules),
        _FIR: getattr(attr, "fir", settings[_FIR]),
    }

_custom_rules_transition = transition(
    implementation = _custom_rules_transition_impl,
    inputs = [_FIR],
    outputs = [_CUSTOM_RULES, _FIR],
)

def _impl(ctx):
    info = ctx.attr.target[0][KritReportInfo]
    script = ctx.actions.declare_file(ctx.label.name + ".sh")
    ctx.actions.write(
        output = script,
        is_executable = True,
        content = """#!/usr/bin/env bash
set -euo pipefail
cat {plain}
for want in {expect}; do
  grep -qF -- "$want" {sarif} || {{ echo "missing in the SARIF report: $want" >&2; exit 1; }}
done
for unwanted in {reject}; do
  if grep -qF -- "$unwanted" {sarif}; then echo "unexpected in the SARIF report: $unwanted" >&2; exit 1; fi
done
""".format(
            plain = info.plain.short_path,
            sarif = info.sarif.short_path,
            expect = " ".join(["'%s'" % e for e in ctx.attr.expect]),
            reject = " ".join(["'%s'" % e for e in ctx.attr.reject]),
        ),
    )
    return [DefaultInfo(
        executable = script,
        runfiles = ctx.runfiles(files = [info.plain, info.sarif]),
    )]

custom_rules_report_test = rule(
    implementation = _impl,
    test = True,
    attrs = {
        "target": attr.label(aspects = [krit_aspect], cfg = _custom_rules_transition, mandatory = True),
        "custom_rules": attr.label(mandatory = True, doc = "The value of --@krit//:custom_rules for target."),
        "fir": attr.bool(default = True, doc = "The value of --@krit//:fir for target."),
        "expect": attr.string_list(doc = "Substrings the SARIF report must contain."),
        "reject": attr.string_list(doc = "Substrings the SARIF report must not contain."),
    },
)

def _with_custom_rules_impl(ctx):
    return [DefaultInfo(files = depset(transitive = [t[DefaultInfo].files for t in ctx.attr.target]))]

with_custom_rules = rule(
    implementation = _with_custom_rules_impl,
    doc = "The files of target, built with --@krit//:custom_rules set to custom_rules.",
    attrs = {
        "target": attr.label(cfg = _custom_rules_transition, mandatory = True),
        "custom_rules": attr.label(mandatory = True, doc = "The value of --@krit//:custom_rules for target."),
    },
)
