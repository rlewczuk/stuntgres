from __future__ import annotations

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
        """Retain ordinary exception arguments and absent native context."""
        err = errors.OperationalError("boom")
        self.assertEqual(str(err), "boom")
        self.assertEqual(err.args, ("boom",))
        self.assertIsNone(err.pgconn)
        self.assertIsNone(err.pgresult)
        self.assertIsNone(err.sqlstate)

    def test_keyword_arguments(self) -> None:
        """Retain connection and result objects by identity."""
        a = object()
        b = object()
        err = errors.Error("x", pgconn=a, pgresult=b)
        self.assertIs(err.pgconn, a)
        self.assertIs(err.pgresult, b)

    def test_sqlstate_on_subclass(self) -> None:
        """Allow specialized exceptions to inherit a class-level SQLSTATE."""
        class Custom(errors.DataError):
            """Represent the independently specified SQLSTATE specialization."""

            sqlstate = "22012"

        self.assertEqual(Custom("x").sqlstate, "22012")
