"""Tests of fir_coverage.py's findings-parity check: python3 -m unittest discover -s ci"""

import json
import os
import tempfile
import unittest

import fir_coverage


def sarif(*results):
    return {"runs": [{"results": [
        {"ruleId": rule, "locations": [{"physicalLocation": {
            "artifactLocation": {"uri": f"file:///w/playground/fir-coverage-android/{path}"},
            "region": {"startLine": line}}}]}
        for rule, path, line in results]}]}


class ParityTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)

    def write(self, name, data):
        path = os.path.join(self.dir.name, name)
        with open(path, "w", encoding="utf-8") as f:
            json.dump(data, f)
        return path

    def run_parity(self, gradle, bazel, **kwargs):
        out = os.path.join(self.dir.name, "out.json")
        return fir_coverage.parity(out, [self.write("g.sarif", gradle)], [self.write("b.sarif", bazel)], **kwargs)

    MARK = ("custom/firsample.ParityMarker", "app/P.kt", 3)
    UNUSED = ("style/UnusedVariable", "app/P.kt", 4)

    def test_same_findings_with_the_required_rule_pass(self):
        result = self.run_parity(sarif(self.MARK, self.UNUSED), sarif(self.MARK, self.UNUSED),
                                 required_rules=("firsample.ParityMarker",))
        self.assertTrue(result["passed"])
        self.assertEqual(result["matched"], 2)

    def test_custom_rule_on_one_side_fails(self):
        result = self.run_parity(sarif(self.MARK, self.UNUSED), sarif(self.UNUSED),
                                 required_rules=("firsample.ParityMarker",))
        self.assertFalse(result["passed"])
        self.assertEqual(result["onlyGradle"], ["firsample.ParityMarker app/P.kt:3"])
        self.assertEqual(result["missingRules"], ["firsample.ParityMarker"])

    def test_required_rule_on_neither_side_fails(self):
        result = self.run_parity(sarif(self.UNUSED), sarif(self.UNUSED), required_rules=("firsample.ParityMarker",))
        self.assertFalse(result["passed"])
        self.assertEqual(result["missingRules"], ["firsample.ParityMarker"])

    def test_allowlisted_difference_passes_and_is_listed(self):
        allow = {("bazel", "UnusedVariable app/P.kt:4"): "explained"}
        result = self.run_parity(sarif(self.MARK), sarif(self.MARK, self.UNUSED), allowlist=allow)
        self.assertTrue(result["passed"])
        self.assertEqual(result["onlyBazel"], [])
        self.assertEqual(result["allowed"], ["bazel: UnusedVariable app/P.kt:4 (explained)"])

    def test_allowlist_entry_on_the_wrong_side_does_not_hide_the_difference(self):
        allow = {("gradle", "UnusedVariable app/P.kt:4"): "explained"}
        result = self.run_parity(sarif(self.MARK), sarif(self.MARK, self.UNUSED), allowlist=allow)
        self.assertFalse(result["passed"])
        self.assertEqual(result["onlyBazel"], ["UnusedVariable app/P.kt:4"])
        self.assertEqual(result["staleAllowlist"], ["gradle: UnusedVariable app/P.kt:4"])

    def test_stale_allowlist_entry_fails(self):
        allow = {("gradle", "UnusedVariable app/P.kt:4"): "explained"}
        result = self.run_parity(sarif(self.MARK, self.UNUSED), sarif(self.MARK, self.UNUSED), allowlist=allow)
        self.assertFalse(result["passed"])
        self.assertEqual(result["staleAllowlist"], ["gradle: UnusedVariable app/P.kt:4"])

    def test_gradle_only_prefix_is_not_compared(self):
        shared = ("style/UnusedVariable", "shared/S.kt", 1)
        result = self.run_parity(sarif(self.MARK, shared), sarif(self.MARK), gradle_only=("shared/",))
        self.assertTrue(result["passed"])
        self.assertEqual(result["gradleOnlyFindings"], 1)

    def test_empty_gradle_side_fails(self):
        result = self.run_parity(sarif(), sarif())
        self.assertFalse(result["passed"])
        self.assertEqual(result["matched"], 0)

    def test_bazel_finding_under_a_gradle_only_prefix_fails(self):
        shared = ("style/UnusedVariable", "shared/S.kt", 1)
        result = self.run_parity(sarif(self.MARK, shared), sarif(self.MARK, shared), gradle_only=("shared/",))
        self.assertFalse(result["passed"])
        self.assertEqual(result["bazelInGradleOnly"], ["UnusedVariable shared/S.kt:1"])
        self.assertEqual(result["onlyBazel"], [])

    def run_main(self, *options):
        out = os.path.join(self.dir.name, "main.json")
        gradle = self.write("g.sarif", sarif(self.MARK))
        bazel = self.write("b.sarif", sarif(self.MARK, self.UNUSED))
        code = fir_coverage.main(["fir_coverage.py", "parity", out, *options, "--gradle", gradle, "--bazel", bazel])
        if code != 0:
            return code, None
        with open(out, encoding="utf-8") as f:
            return code, json.load(f)

    def test_main_reads_thresholds_then_allowlist(self):
        thresholds = self.write("t.json", {"checks": {"findings-parity": {
            "required": True, "requiredRules": ["firsample.ParityMarker"], "gradleOnly": ["rules/"]}}})
        allow = self.write("allow.json", {"entries": [
            {"side": "bazel", "key": "UnusedVariable app/P.kt:4", "reason": "explained"}]})
        code, result = self.run_main("--thresholds", thresholds, "--allowlist", allow)
        self.assertEqual(code, 0)
        self.assertTrue(result["passed"], result)
        self.assertEqual(result["allowed"], ["bazel: UnusedVariable app/P.kt:4 (explained)"])

    def test_main_rejects_allowlist_before_thresholds(self):
        thresholds = self.write("t.json", {"checks": {}})
        allow = self.write("allow.json", {"entries": []})
        code, _ = self.run_main("--allowlist", allow, "--thresholds", thresholds)
        self.assertEqual(code, 2)

    def test_allowlist_entry_without_a_reason_is_rejected(self):
        path = self.write("allow.json", {"entries": [{"side": "gradle", "key": "R a.kt:1", "reason": " "}]})
        with self.assertRaises(ValueError):
            fir_coverage.load_allowlist(path)

    def test_checked_in_allowlist_loads(self):
        here = os.path.dirname(os.path.abspath(__file__))
        fir_coverage.load_allowlist(os.path.join(here, "findings-parity-allowlist.json"))


if __name__ == "__main__":
    unittest.main()
