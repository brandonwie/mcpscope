"""Small, synthetic checks for the coverage report. No compilers or desktop needed."""

from contextlib import redirect_stdout
import io
import json
from pathlib import Path
import runpy
import subprocess
import tempfile
import unittest
from unittest.mock import patch


coverage = runpy.run_path(str(Path(__file__).with_name("test-coverage.py")))


class ReportTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()

    def profile(self, name, body):
        path = self.root / name
        path.write_text("mode: atomic\n" + body)
        return path

    def test_overlap_is_counted_once_with_statement_weights(self):
        first = self.profile("go-tests.out", "m/app/a.go:1.1,4.2 8 5\nm/app/a.go:7.1,7.4 2 0\n")
        cli = self.profile("go-cli.out", "m/app/a.go:1.1,4.2 8 2\nm/app/b.go:1.1,2.4 5 1\n")
        blocks, hits = coverage["go_blocks"]([first, cli], self.root / "go.out")
        self.assertEqual(len(blocks), 3)
        self.assertEqual(len(hits["go-tests"] & hits["go-cli"]), 1)
        self.assertEqual(sum(weight for weight, hit in blocks.values() if hit), 13)
        self.assertEqual(sum(weight for weight, hit in blocks.values()), 15)

    def test_conflicting_or_empty_profiles_fail(self):
        first = self.profile("first", "m/app/a.go:1.1,4.2 8 1\n")
        for body in ("", "m/app/a.go:1.1,4.2 9 1\n", "m/app/a.go:2.1,3.2 4 -1\n"):
            with self.subTest(body=body), self.assertRaises(ValueError):
                coverage["go_blocks"]([first, self.profile("second", body)], self.root / "go.out")

    def test_swift_duplicate_lines_are_merged_and_zero_hits_are_kept(self):
        source = coverage["MAC"] / "Sources/MCPScopeApp/main.swift"
        other = source.with_name("Other.swift")
        text = f"SF:{source}\nDA:4,0\nDA:5,0\nSF:Test.swift\nDA:99,1\nSF:{source}\nDA:4,2\n"
        rows, missing = coverage["swift_lines"](text, {source, other})
        self.assertEqual(rows, {("macos/Sources/MCPScopeApp/main.swift", 4): True,
                                ("macos/Sources/MCPScopeApp/main.swift", 5): False})
        self.assertEqual(missing, {other})

    def test_apple_python_can_supply_the_default_sdk_in_the_environment(self):
        current, older = self.root / "MacOSX27.sdk", self.root / "MacOSX26.sdk"
        alias = self.root / "MacOSX.sdk"
        current.mkdir()
        older.mkdir()
        alias.symlink_to(current)
        select = coverage["select_sdk"]
        tried = []

        def default(*args, env, capture):
            self.assertNotIn("SDKROOT", env)
            return str(alias)

        def probe(command, env, **kwargs):
            sdk = Path(env["SDKROOT"])
            tried.append(sdk)
            return subprocess.CompletedProcess(command, int(sdk != older))

        with patch.dict(select.__globals__, run=default), patch.object(subprocess, "run", probe), redirect_stdout(io.StringIO()):
            env = {"SDKROOT": str(alias)}
            select(env)
            self.assertEqual(tried, [current, older])
            self.assertEqual(env["SDKROOT"], str(older))
            select(env)
            self.assertEqual(tried, [current, older], "a specific older SDK should stay selected")

    def test_one_changed_line_counts_the_whole_go_block_once(self):
        rows = [("a.go", 1, 6, 3, True), ("a.go", 7, 7, 1, False), ("b.go", 4, 9, 9, True)]
        counts = coverage["summarize"](rows, {"a.go": {4, 5, 7}}, str)
        self.assertEqual(counts["changed"], {"covered": 3, "total": 4, "percent": 75.0})

    def test_threshold_is_strict_for_totals_and_changes(self):
        profile = self.profile("go-tests.out", "m/app/a.go:1.1,1.4 9 1\nm/app/a.go:2.1,2.4 1 0\n")
        report = coverage["report"]
        with patch.dict(report.__globals__, run=lambda *args, **kwargs: "m",
                        changed_lines=lambda base: {"app/a.go": {2}} if base else {}), redirect_stdout(io.StringIO()):
            report(self.root, [profile], {"m/app"}, None, None, 89, {})
            with self.assertRaises(SystemExit):
                report(self.root, [profile], {"m/app"}, None, None, 90, {})
            with self.assertRaises(SystemExit):
                report(self.root, [profile], {"m/app"}, None, "base", 89, {})
            with self.assertRaises(ValueError):
                report(self.root, [profile], {"m/app", "m/missing"}, None, None, 89, {})
        counts = json.loads((self.root / "summary.json").read_text())["Go statements"]
        self.assertEqual(counts["total"]["percent"], 90)
        self.assertEqual(counts["changed"]["percent"], 0)


if __name__ == "__main__":
    unittest.main()
