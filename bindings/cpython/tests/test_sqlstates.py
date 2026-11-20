"""Tests of the generated SQLSTATE classes and of the tool that writes them."""
from __future__ import annotations

import contextlib
import importlib.util
import io
import os
import pickle
import tempfile
import unittest
from typing import Any

from stuntgres import _sqlstates
from stuntgres import errors as e

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def load_tool() -> Any:
    """Import tools/gen_sqlstates.py, which is a script and not in a package."""
    path = os.path.join(ROOT, "tools", "gen_sqlstates.py")
    spec = importlib.util.spec_from_file_location("gen_sqlstates", path)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class SqlstateClassesTest(unittest.TestCase):
    def test_counts(self) -> None:
        self.assertEqual(len(_sqlstates._CODES), 253)
        self.assertEqual(len(_sqlstates._BY_CODE), 253)
        self.assertEqual(len(_sqlstates._BASES), 41)
        names = [name for _code, name in _sqlstates._CODES]
        self.assertEqual(len(set(names)), 253)

    def test_lookup(self) -> None:
        cls = e.lookup("23505")  # type: ignore[attr-defined]
        self.assertIs(cls, _sqlstates.lookup("23505"))
        self.assertEqual(cls.__name__, "UniqueViolation")
        self.assertEqual(cls.__module__, "stuntgres.errors")
        self.assertEqual(cls.__doc__, "The server reported SQLSTATE 23505.")
        self.assertEqual(cls.sqlstate, "23505")
        self.assertIs(cls, e.UniqueViolation)  # type: ignore[attr-defined]
        self.assertIs(_sqlstates.lookup("42p01"), _sqlstates.lookup("42P01"))
        with self.assertRaises(KeyError):
            _sqlstates.lookup("99999")
        with self.assertRaises(KeyError):
            _sqlstates.lookup("00000")
        with self.assertRaises(KeyError):
            _sqlstates.lookup("01000")

    def test_names_and_bases(self) -> None:
        expected = {
            "02000": ("NoData", e.DatabaseError),
            "08006": ("ConnectionFailure", e.OperationalError),
            "0A000": ("FeatureNotSupported", e.NotSupportedError),
            "21000": ("CardinalityViolation", e.ProgrammingError),
            "22012": ("DivisionByZero", e.DataError),
            "22001": ("StringDataRightTruncation", e.DataError),
            "22004": ("NullValueNotAllowed", e.DataError),
            "23503": ("ForeignKeyViolation", e.IntegrityError),
            "23505": ("UniqueViolation", e.IntegrityError),
            "25P02": ("InFailedSqlTransaction", e.InternalError),
            "2F002": ("ModifyingSqlDataNotPermitted", e.OperationalError),
            "38002": ("ModifyingSqlDataNotPermittedExt", e.OperationalError),
            "39004": ("NullValueNotAllowedExt", e.OperationalError),
            "3B001": ("InvalidSavepointSpecification", e.OperationalError),
            "40001": ("SerializationFailure", e.OperationalError),
            "40P01": ("DeadlockDetected", e.OperationalError),
            "42601": ("SyntaxError", e.ProgrammingError),
            "42P01": ("UndefinedTable", e.ProgrammingError),
            "42883": ("UndefinedFunction", e.ProgrammingError),
            "53300": ("TooManyConnections", e.OperationalError),
            "57014": ("QueryCanceled", e.OperationalError),
            "57P01": ("AdminShutdown", e.OperationalError),
            "F0000": ("ConfigFileError", e.OperationalError),
            "HV000": ("FdwError", e.OperationalError),
            "P0001": ("RaiseException", e.ProgrammingError),
            "XX000": ("InternalError_", e.InternalError),
            "XX001": ("DataCorrupted", e.InternalError),
        }
        for code, (name, base) in expected.items():
            cls = _sqlstates.lookup(code)
            self.assertEqual(cls.__name__, name, code)
            self.assertIs(cls.__bases__[0], base, code)
            self.assertIs(getattr(e, name), cls, code)

    def test_base_classes_are_not_replaced(self) -> None:
        self.assertEqual(e.InternalError.__module__, "stuntgres")
        self.assertIsNone(e.InternalError.sqlstate)
        self.assertTrue(issubclass(e.InternalError_, e.InternalError))  # type: ignore

    def test_class_for(self) -> None:
        class_for = _sqlstates.class_for
        self.assertIs(class_for("23505"), _sqlstates.lookup("23505"))
        self.assertIs(class_for("23999"), e.IntegrityError)
        self.assertIs(class_for("42ZZZ"), e.ProgrammingError)
        self.assertIs(class_for("XX999"), e.InternalError)
        self.assertIs(class_for("P0999"), e.ProgrammingError)
        self.assertIs(class_for("ZZ001"), e.DatabaseError)
        self.assertIs(class_for("00000"), e.DatabaseError)
        self.assertIs(class_for(""), e.DatabaseError)
        self.assertIs(class_for(None), e.DatabaseError)

    def test_instances(self) -> None:
        error = e.UniqueViolation("boom")  # type: ignore[attr-defined]
        self.assertIsInstance(error, e.IntegrityError)
        self.assertIsInstance(error, e.DatabaseError)
        self.assertEqual(str(error), "boom")
        self.assertEqual(error.sqlstate, "23505")
        self.assertIsNone(error.pgresult)
        copy = pickle.loads(pickle.dumps(error))
        self.assertIs(type(copy), type(error))
        self.assertEqual(copy.args, ("boom",))


class GeneratorToolTest(unittest.TestCase):
    def test_module_is_what_the_tool_writes(self) -> None:
        tool = load_tool()
        with open(tool.TARGET, encoding="ascii") as fh:
            on_disk = fh.read()
        self.assertEqual(tool.render(tool.read_table()), on_disk)
        self.assertEqual(tool.main(["--check"]), 0)

    def test_table(self) -> None:
        tool = load_tool()
        classes = tool.read_table()
        self.assertEqual(len(classes), 41)
        self.assertEqual(sum(len(cls.codes) for cls in classes), 253)
        first = classes[0]
        self.assertEqual((first.prefix, first.base, first.title), (
            "02", "DatabaseError", "No Data",
        ))
        self.assertEqual(first.codes[0], ("02000", "no_data"))
        last = classes[-1]
        self.assertEqual((last.prefix, last.base, last.title), (
            "XX", "InternalError", "Internal Error",
        ))
        self.assertEqual(last.codes[-1], ("XX002", "index_corrupted"))

    def test_class_name(self) -> None:
        tool = load_tool()
        taken: set[str] = set()
        self.assertEqual(tool.class_name("unique_violation", taken), "UniqueViolation")
        self.assertEqual(
            tool.class_name("sqlclient_unable_to_establish_sqlconnection", taken),
            "SqlclientUnableToEstablishSqlconnection",
        )
        self.assertEqual(tool.class_name("internal_error", taken), "InternalError_")
        self.assertEqual(
            tool.class_name("unique_violation", taken), "UniqueViolationExt"
        )
        with self.assertRaises(ValueError) as caught:
            tool.class_name("unique_violation", taken)
        self.assertEqual(
            str(caught.exception),
            "no free class name for the condition unique_violation",
        )

    def test_bad_tables(self) -> None:
        tool = load_tool()
        cases = {
            "class 08 Nope Title\n": "t.txt:3: bad class line: class 08 Nope Title",
            "08000 a\n": "t.txt:3: bad code line: 08000 a",
            "class 08 OperationalError T\n0800 a\n": "t.txt:4: bad code line: 0800 a",
            "class 08 OperationalError T\n09000 a\n":
                "t.txt:4: misplaced or repeated code: 09000 a",
            "class 08 OperationalError T\n08000 a\n08000 b\n":
                "t.txt:5: misplaced or repeated code: 08000 b",
        }
        with tempfile.TemporaryDirectory() as directory:
            path = os.path.join(directory, "t.txt")
            for text, message in cases.items():
                with open(path, "w", encoding="ascii") as fh:
                    fh.write("# a comment line\n\n" + text)
                with self.assertRaises(ValueError) as caught:
                    tool.read_table(path)
                self.assertEqual(str(caught.exception), message)

    def test_render_small_table(self) -> None:
        tool = load_tool()
        classes = [tool.SqlClass("23", "IntegrityError", "Integrity", [
            ("23505", "unique_violation"),
        ])]
        text = tool.render(classes)
        self.assertIn('    "23": e.IntegrityError,\n', text)
        self.assertIn(
            '    # Class 23 - Integrity\n    ("23505", "UniqueViolation"),\n', text
        )
        self.assertTrue(text.startswith('"""Exception classes named after'))
        self.assertTrue(text.endswith("_install()\n"))

    def test_usage(self) -> None:
        tool = load_tool()
        stderr = io.StringIO()
        with contextlib.redirect_stderr(stderr):
            self.assertEqual(tool.main(["--nope"]), 2)
        self.assertEqual(stderr.getvalue(), "usage: gen_sqlstates.py [--check]\n")
