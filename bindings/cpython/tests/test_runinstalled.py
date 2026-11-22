"""Tests of tools/runinstalled.py: the runner against an unpacked wheel."""
from __future__ import annotations

import os
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
TOOL = os.path.join(ROOT, "tools", "runinstalled.py")


class RunInstalledTest(unittest.TestCase):
    def run_tool(self, *args: str) -> "subprocess.CompletedProcess[str]":
        return subprocess.run(
            [sys.executable, "-W", "error", TOOL, *args],
            capture_output=True, text=True, timeout=120,
        )

    def test_usage(self) -> None:
        for args in ((), ("--mode", "unit")):
            done = self.run_tool(*args)
            self.assertEqual(done.returncode, 2)
            self.assertEqual(
                done.stderr,
                "usage: runinstalled.py SITE --mode <mode> [selector ...]\n",
            )

    def test_no_package(self) -> None:
        empty = tempfile.mkdtemp(prefix="stuntgres-site-")
        self.addCleanup(shutil.rmtree, empty)
        done = self.run_tool(empty, "--mode", "unit")
        self.assertEqual(done.returncode, 3)
        self.assertEqual(
            done.stderr, f"runinstalled: no package stuntgres in {empty}\n"
        )

    def site(self, version: str) -> str:
        """A copy of the package, as an unpacked wheel, saying `version`."""
        site = tempfile.mkdtemp(prefix="stuntgres-site-")
        self.addCleanup(shutil.rmtree, site)
        shutil.copytree(
            os.path.join(ROOT, "stuntgres"), os.path.join(site, "stuntgres"),
            ignore=shutil.ignore_patterns("__pycache__", "_lib"),
        )
        with open(
            os.path.join(site, "stuntgres", "_version.py"), "w", encoding="utf-8"
        ) as fh:
            fh.write("from __future__ import annotations\n\n")
            fh.write(f'__version__ = "{version}"\n')
        return site

    def test_the_tests_see_the_installed_package(self) -> None:
        selector = "test_skeleton.SkeletonTest.test_version"
        done = self.run_tool(self.site("9.9.9"), "--mode", "unit", selector)
        self.assertEqual(done.returncode, 1)
        self.assertIn("AssertionError: '9.9.9' != '0.1.0'", done.stderr)
        done = self.run_tool(self.site("0.1.0"), "--mode", "unit", selector)
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertRegex(done.stderr, r"Ran 1 test in [0-9.]+s\n\nOK\n$")
