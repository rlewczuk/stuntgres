from __future__ import annotations

import ast
from pathlib import Path
import unittest

import stuntgres.errors as errors


class ErrorsTest(unittest.TestCase):
    """Exercise the native-independent exception foundation."""

    def test_hierarchy(self) -> None:
        """Keep the two roots distinct and preserve database and timeout bases."""
        self.assertTrue(issubclass(errors.Warning, Exception))
        self.assertTrue(issubclass(errors.Error, Exception))
        self.assertFalse(issubclass(errors.Warning, errors.Error))
        self.assertFalse(issubclass(errors.Error, errors.Warning))
        self.assertTrue(issubclass(errors.InterfaceError, errors.Error))
        self.assertTrue(issubclass(errors.DatabaseError, errors.Error))
        self.assertFalse(issubclass(errors.InterfaceError, errors.DatabaseError))
        for child in (
            errors.DataError,
            errors.OperationalError,
            errors.IntegrityError,
            errors.InternalError,
            errors.ProgrammingError,
            errors.NotSupportedError,
        ):
            with self.subTest(child=child):
                self.assertTrue(issubclass(child, errors.DatabaseError))
        for child in (
            errors.ConnectionTimeout,
            errors.CancellationTimeout,
            errors.WaitTimeout,
        ):
            with self.subTest(child=child):
                self.assertTrue(issubclass(child, errors.OperationalError))

    def test_module_name(self) -> None:
        """Expose the public package name in exception class representations."""
        self.assertEqual(
            repr(errors.OperationalError), "<class 'stuntgres.OperationalError'>"
        )

    def test_attributes(self) -> None:
        """Retain ordinary exception arguments and empty extension attributes."""
        err = errors.OperationalError("boom")
        self.assertEqual(str(err), "boom")
        self.assertEqual(err.args, ("boom",))
        self.assertIsNone(err.pgconn)
        self.assertIsNone(err.pgresult)
        self.assertIsNone(err.sqlstate)
        self.assertIsNone(err.diag)

    def test_keyword_arguments(self) -> None:
        """Retain connection and result objects by identity."""
        a = object()
        b = object()
        err = errors.Error("x", pgconn=a, pgresult=b)
        self.assertIs(err.pgconn, a)
        self.assertIs(err.pgresult, b)

    def test_diag_factory(self) -> None:
        """Pass the exception itself to the installed diagnostics factory."""
        err = errors.Error("x")
        errors._diag_factory = lambda err: ("diag", err)
        try:
            self.assertEqual(err.diag, ("diag", err))
        finally:
            errors._diag_factory = None

    def test_sqlstate_on_subclass(self) -> None:
        """Allow specialized exceptions to inherit a class-level SQLSTATE."""
        class Custom(errors.DataError):
            """Represent the independently specified SQLSTATE specialization."""

            sqlstate = "22012"

        self.assertEqual(Custom("x").sqlstate, "22012")

    def test_runtime_imports(self) -> None:
        """Keep native handle imports solely inside the typing-only guard."""
        source = Path(errors.__file__).read_text(encoding="utf-8")
        self.assertNotIn("import ctypes", source)
        self.assertIn(
            "if TYPE_CHECKING:\n    from .pq import PGconn, PGresult", source
        )
        tree = ast.parse(source)
        package_imports = []
        for node in ast.walk(tree):
            if isinstance(node, ast.ImportFrom):
                if node.level or (node.module or "").split(".")[0] == "stuntgres":
                    package_imports.append(node)
            elif isinstance(node, ast.Import):
                self.assertFalse(
                    any(alias.name.split(".")[0] == "stuntgres"
                        for alias in node.names)
                )
        self.assertEqual(len(package_imports), 1)
        package_import = package_imports[0]
        self.assertEqual(package_import.level, 1)
        self.assertEqual(package_import.module, "pq")
        self.assertEqual(
            [(alias.name, alias.asname) for alias in package_import.names],
            [("PGconn", None), ("PGresult", None)],
        )
        self.assertTrue(
            any(
                isinstance(node, ast.If)
                and isinstance(node.test, ast.Name)
                and node.test.id == "TYPE_CHECKING"
                and package_import in node.body
                for node in tree.body
            )
        )
