"""Verify the pinned DB-API compliance suite and its provenance."""
from __future__ import annotations

import hashlib
import importlib
from pathlib import Path
import unittest
import warnings

PATH = Path(__file__).resolve().parent / "third_party" / "dbapi20.py"


class VendoredSuiteTest(unittest.TestCase):
    """Check pristine vendor bytes, import compatibility and recorded origin."""

    def test_bytes(self) -> None:
        """Match the independently pinned checksum and byte length."""
        data = PATH.read_bytes()
        self.assertEqual(
            hashlib.sha256(data).hexdigest(),
            "9d58f464d96d93e9b2b1442034711160203b0d0ca51459c2804f0cee48ca8ce9",
        )
        self.assertEqual(len(data), 31973)

    def test_imports_with_warnings_as_errors(self) -> None:
        """Import the upstream unittest class without emitting warnings."""
        with warnings.catch_warnings():
            warnings.simplefilter("error")
            module = importlib.import_module("tests.third_party.dbapi20")
        self.assertEqual(module.__version__, "1.15.0")
        self.assertTrue(issubclass(module.DatabaseAPI20Test, unittest.TestCase))

    def test_method_count(self) -> None:
        """Count resulting test attributes rather than source declarations."""
        module = importlib.import_module("tests.third_party.dbapi20")
        self.assertEqual(
            sum(name.startswith("test_") for name in vars(module.DatabaseAPI20Test)),
            36,
        )

    def test_provenance(self) -> None:
        """Retain the pinned checksum, commit and exact public-domain statement."""
        provenance = PATH.with_name("PROVENANCE.md").read_text(encoding="utf-8")
        self.assertIn(
            "9d58f464d96d93e9b2b1442034711160203b0d0ca51459c2804f0cee48ca8ce9",
            provenance,
        )
        self.assertIn("ea7cb1b48894a2858e79cc6709105f9f1b3948d1", provenance)
        self.assertIn(
            "This software is Public Domain and may be used without restrictions.",
            provenance,
        )
