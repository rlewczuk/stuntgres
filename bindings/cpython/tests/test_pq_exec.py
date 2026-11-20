from __future__ import annotations

import ctypes
import os
import time
import unittest
from typing import Any
from unittest import mock

from stuntgres import errors
from stuntgres.pq import ConnStatus, DiagnosticField, ExecStatus, PGconn, PGresult
from stuntgres.pq._params import (
    prepare_params, prepared_params, query_params, types_array, values_arrays,
)
from stuntgres.pq._pgconn_exec import check_sent, make_result
from tests import support


class ExecTest(support.DatabaseTestCase):
    """Exercise execution against independently specified PostgreSQL results."""

    def setUp(self) -> None:
        super().setUp()
        self.conn = PGconn.connect(self.conninfo.encode())
        self.addCleanup(self.conn.finish)

    def _result(self, result: PGresult | None) -> PGresult:
        self.assertIsNotNone(result)
        assert result is not None
        self.addCleanup(result.clear)
        return result

    def _error(self, result: PGresult, state: bytes, message: bytes) -> None:
        self.assertEqual(result.status, ExecStatus.FATAL_ERROR)
        self.assertEqual(result.error_field(DiagnosticField.SQLSTATE), state)
        self.assertEqual(result.error_field(DiagnosticField.MESSAGE_PRIMARY), message)

    def test_exec(self) -> None:
        result = self._result(self.conn.exec_(b"select 1 as a, null::text as b, '' as c"))
        self.assertEqual(result.status, ExecStatus.TUPLES_OK)
        self.assertEqual(result.get_rows(0, 9), [(b"1", None, b"")])

    def test_exec_multi_returns_last(self) -> None:
        result = self._result(self.conn.exec_(b"select 1; select 2, 3"))
        self.assertEqual(result.get_rows(0, 9), [(b"2", b"3")])

    def test_exec_multi_stops_at_error(self) -> None:
        result = self._result(self.conn.exec_(b"select 1; select 1/0; select 3"))
        self._error(result, b"22012", b"division by zero")
        self.assertEqual(self.conn.transaction_status, 0)

    def test_transaction_status(self) -> None:
        result = self._result(self.conn.exec_(b"begin"))
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        self.assertEqual(result.command_status, b"BEGIN")
        self.assertEqual(self.conn.transaction_status, 2)
        self._result(self.conn.exec_(b"select 1/0"))
        self.assertEqual(self.conn.transaction_status, 3)
        result = self._result(self.conn.exec_(b"select 1"))
        self._error(result, b"25P02", (
            b"current transaction is aborted, commands ignored until "
            b"end of transaction block"
        ))
        result = self._result(self.conn.exec_(b"rollback"))
        self.assertEqual(result.command_status, b"ROLLBACK")
        self.assertEqual(self.conn.transaction_status, 0)

    def test_exec_params(self) -> None:
        result = self._result(self.conn.exec_params(
            b"select $1::int4 + 1, $2::text, $3", [b"41", None, b"x"]
        ))
        self.assertEqual(result.get_rows(0, 9), [(b"42", None, b"x")])
        self.assertEqual([result.ftype(i) for i in range(3)], [23, 25, 25])

    def test_exec_params_types(self) -> None:
        result = self._result(self.conn.exec_params(
            b"select $1, $2", [b"5", b"abc"], [23, 25]
        ))
        self.assertEqual(result.get_rows(0, 9), [(b"5", b"abc")])
        self.assertEqual([result.ftype(i) for i in range(2)], [23, 25])

    def test_exec_params_binary(self) -> None:
        result = self._result(self.conn.exec_params(
            b"select $1::int4, $2::bytea",
            [b"\x00\x00\x01\x00", b"\x00\xff"], None, [1, 1], 1,
        ))
        self.assertEqual(result.binary_tuples, 1)
        self.assertEqual(result.get_rows(0, 9), [(b"\x00\x00\x01\x00", b"\x00\xff")])
        self.assertEqual([result.fformat(i) for i in range(2)], [1, 1])

    def test_exec_params_buffers(self) -> None:
        result = self._result(self.conn.exec_params(
            b"select $1::bytea", [bytearray(b"ab")], None, [1]
        ))
        self.assertEqual(result.get_rows(0, 9), [(b"\\x6162",)])
        result = self._result(self.conn.exec_params(
            b"select $1::text", [memoryview(b"mv")]
        ))
        self.assertEqual(result.get_rows(0, 9), [(b"mv",)])

    def test_exec_params_no_values(self) -> None:
        for values in (None, []):
            with self.subTest(values=values):
                result = self._result(self.conn.exec_params(b"select 7", values))
                self.assertEqual(result.get_rows(0, 9), [(b"7",)])

    def test_exec_params_errors(self) -> None:
        cases = (
            (b"select 1; select 2", [], b"42601",
             b"cannot insert multiple commands into a prepared statement"),
            (b"select $1::int4", [b"zz"], b"22P02",
             b'invalid input syntax for type integer: "zz"'),
            (b"select $1::int4, $2::int4", [b"1"], b"08P01",
             b'bind message supplies 1 parameters, but prepared statement "" '
             b"requires 2"),
        )
        for command, values, state, message in cases:
            with self.subTest(command=command):
                self._error(self._result(self.conn.exec_params(command, values)),
                            state, message)

    def test_argument_errors(self) -> None:
        with self.assertRaises(ValueError) as caught:
            self.conn.exec_params(b"select $1", [b"1"], [23, 23])
        self.assertEqual(str(caught.exception), "got 1 param_values but 2 param_types")
        with self.assertRaises(ValueError) as caught:
            self.conn.exec_params(b"select $1", [b"1"], None, [0, 0])
        self.assertEqual(str(caught.exception), "got 1 param_values but 2 param_formats")
        with self.assertRaises(TypeError) as caught:
            self.conn.exec_("select 1")
        self.assertEqual(str(caught.exception), "bytes expected, got str")

    def test_send_query_all_results(self) -> None:
        self.conn.send_query(
            b"select 1 as a; select 'x' as b, 2 as c; select 1/0; select 4"
        )
        results = []
        while (result := self.conn.get_result()) is not None:
            results.append(self._result(result))
        self.assertEqual(len(results), 3)
        self.assertEqual(results[0].status, ExecStatus.TUPLES_OK)
        self.assertEqual(results[0].get_rows(0, 9), [(b"1",)])
        self.assertEqual(results[1].status, ExecStatus.TUPLES_OK)
        self.assertEqual(results[1].get_rows(0, 9), [(b"x", b"2")])
        self.assertEqual(results[2].status, ExecStatus.FATAL_ERROR)
        self.assertEqual(results[2].error_field(DiagnosticField.SQLSTATE), b"22012")
        self.assertEqual(self.conn.is_busy(), 0)
        self.assertIsNone(self.conn.get_result())
        self.assertEqual(self.conn.transaction_status, 0)

    def test_busy_and_consume(self) -> None:
        self.conn.send_query(b"select pg_sleep(0.2), 5")
        self.assertEqual(self.conn.flush(), 0)
        self.assertEqual(self.conn.is_busy(), 1)
        self.assertEqual(self.conn.transaction_status, 1)
        with self.assertRaises(errors.OperationalError) as caught:
            self.conn.send_query(b"select 2")
        self.assertEqual(str(caught.exception),
                         "send_query failed: another command is already in progress")
        deadline = time.monotonic() + 10.0
        while self.conn.is_busy():
            remaining = deadline - time.monotonic()
            self.assertGreater(remaining, 0)
            support.wait_readable(self.conn.socket, remaining)
            self.conn.consume_input()
        self.assertEqual(self.conn.is_busy(), 0)
        result = self._result(self.conn.get_result())
        self.assertEqual(result.get_value(0, 1), b"5")
        self.assertIsNone(self.conn.get_result())

    def test_nonblocking(self) -> None:
        self.assertEqual(self.conn.nonblocking, 0)
        self.conn.nonblocking = 1
        self.assertEqual(self.conn.nonblocking, 1)
        self.conn.nonblocking = 0
        self.assertEqual(self.conn.nonblocking, 0)

    def test_send_query_params(self) -> None:
        self.conn.send_query_params(b"select $1::int4 * 2", [b"21"])
        result = self._result(self.conn.get_result())
        self.assertEqual(result.get_rows(0, 9), [(b"42",)])
        self.assertIsNone(self.conn.get_result())

    def test_empty_query(self) -> None:
        self.conn.send_query(b"")
        result = self._result(self.conn.get_result())
        self.assertEqual(result.status, ExecStatus.EMPTY_QUERY)
        self.assertIsNone(self.conn.get_result())

    def test_idle_calls(self) -> None:
        self.assertIsNone(self.conn.consume_input())
        self.assertEqual(self.conn.is_busy(), 0)
        self.assertEqual(self.conn.flush(), 0)

    def test_bad_connection(self) -> None:
        conn = PGconn.connect(b"nonsense")
        self.addCleanup(conn.finish)
        for name in ("exec_", "send_query"):
            with self.subTest(method=name):
                with self.assertRaises(errors.OperationalError) as caught:
                    getattr(conn, name)(b"select 1")
                self.assertEqual(str(caught.exception),
                                 f"{name} failed: no connection to the server")

    def test_closed(self) -> None:
        self.conn.finish()
        calls = (
            lambda: self.conn.exec_(b"select 1"),
            lambda: self.conn.send_query(b"select 1"),
            self.conn.get_result, self.conn.consume_input, self.conn.is_busy,
            self.conn.flush, lambda: self.conn.nonblocking,
        )
        for call in calls:
            with self.assertRaises(errors.OperationalError) as caught:
                call()
            self.assertEqual(str(caught.exception), "the connection is closed")

    @support.only_modes("oracle", "server")
    def test_terminated_session(self) -> None:
        other = PGconn.connect(self.conninfo.encode())
        self.addCleanup(other.finish)
        command = f"select pg_terminate_backend({self.conn.backend_pid})".encode()
        killed = self._result(other.exec_(command))
        self.assertEqual(killed.get_value(0, 0), b"t")
        result = self._result(self.conn.exec_(b"select 1"))
        self.assertEqual(result.status, ExecStatus.FATAL_ERROR)
        self.assertTrue(result.error_message.startswith(
            b"server closed the connection unexpectedly"
        ))
        self.assertEqual(self.conn.status, ConnStatus.BAD)
        with self.assertRaises(errors.OperationalError) as caught:
            _ = self.conn.socket
        self.assertEqual(str(caught.exception), "the connection is lost")


class ParamsTest(unittest.TestCase):
    """Check argument storage and exact helper layouts without loading a library."""

    def test_values_empty_and_mismatches(self) -> None:
        for values in (None, []):
            self.assertEqual(values_arrays(values, None), (0, None, None, None))
            self.assertEqual(values_arrays(values, []), (0, None, None, None))
            with self.assertRaises(ValueError) as caught:
                values_arrays(values, [0])
            self.assertEqual(str(caught.exception),
                             "got 0 param_values but 1 param_formats")
        with self.assertRaises(ValueError) as caught:
            values_arrays([b"1"], [0, 0])
        self.assertEqual(str(caught.exception), "got 1 param_values but 2 param_formats")

    def test_values_binary_and_buffers(self) -> None:
        mutable = bytearray(b"ab")
        count, values, lengths, formats = values_arrays(
            [None, b"", mutable, memoryview(b"mv"), b"a\0b"], [0, 0, 1, 0, 1]
        )
        mutable[:] = b"zz"
        self.assertEqual(count, 5)
        self.assertEqual(list(lengths), [0, 0, 2, 2, 3])
        self.assertEqual(list(formats), [0, 0, 1, 0, 1])
        pointers = ctypes.cast(values, ctypes.POINTER(ctypes.c_void_p))
        self.assertIsNone(pointers[0])
        self.assertIsNotNone(pointers[1])
        self.assertEqual([
            None if pointers[i] is None else ctypes.string_at(pointers[i], lengths[i])
            for i in range(5)
        ], [None, b"", b"ab", b"mv", b"a\0b"])

    def test_types(self) -> None:
        self.assertIsNone(types_array(None, 3))
        self.assertIsNone(types_array([], 0))
        self.assertIsNone(types_array([], None))
        self.assertEqual(list(types_array([23, 25, 4294967295], 3)),
                         [23, 25, 4294967295])
        self.assertEqual(list(types_array([23, 25], None)), [23, 25])
        for types, count, message in (
            ([], 1, "got 1 param_values but 0 param_types"),
            ([23, 25], 1, "got 1 param_values but 2 param_types"),
        ):
            with self.assertRaises(ValueError) as caught:
                types_array(types, count)
            self.assertEqual(str(caught.exception), message)

    def test_argument_layouts(self) -> None:
        args = query_params(b"select $1", [b"abc"], [25], [0], 1)
        self.assertEqual(len(args), 7)
        self.assertEqual(args[:2], (b"select $1", 1))
        self.assertEqual(list(args[2]), [25])
        self.assertEqual(list(args[3]), [b"abc"])
        self.assertEqual(list(args[4]), [3])
        self.assertEqual(list(args[5]), [0])
        self.assertEqual(args[6], 1)
        self.assertEqual(query_params(b"select 7", None, None, None, 0),
                         (b"select 7", 0, None, None, None, None, 0))
        for types in (None, []):
            self.assertEqual(prepare_params(b"p", b"select 7", types),
                             (b"p", b"select 7", 0, None))
        args = prepare_params(b"p", b"select $1, $2", [23, 25])
        self.assertEqual(len(args), 4)
        self.assertEqual(args[:3], (b"p", b"select $1, $2", 2))
        self.assertEqual(list(args[3]), [23, 25])
        args = prepared_params(b"p", [None, b"a\0b"], [0, 1], 1)
        self.assertEqual(len(args), 6)
        self.assertEqual(args[:2], (b"p", 2))
        self.assertEqual(list(args[3]), [0, 3])
        self.assertEqual(list(args[4]), [0, 1])
        self.assertEqual(args[5], 1)
        pointers = ctypes.cast(args[2], ctypes.POINTER(ctypes.c_void_p))
        self.assertIsNone(pointers[0])
        self.assertEqual(ctypes.string_at(pointers[1], 3), b"a\0b")

    def test_bytes_validation(self) -> None:
        for value in ("bad", bytearray(b"bad")):
            calls = (
                lambda: query_params(value, None, None, None, 0),
                lambda: prepare_params(value, b"select 1", None),
                lambda: prepare_params(b"p", value, None),
                lambda: prepared_params(value, None, None, 0),
            )
            for call in calls:
                with self.assertRaises(TypeError) as caught:
                    call()
                self.assertEqual(str(caught.exception),
                                 f"bytes expected, got {type(value).__name__}")


class ExecUnitTest(unittest.TestCase):
    """Witness native failure branches without passing fake pointers to native code."""

    def setUp(self) -> None:
        self.lib = mock.Mock(pid=os.getpid())
        self.lib.PQerrorMessage.return_value = b"known failure\n"
        self.conn = PGconn(self.lib, 1)
        self.addCleanup(self.conn.finish)

    def _fails(self, call: Any, message: str) -> None:
        with self.assertRaises(errors.OperationalError) as caught:
            call()
        self.assertEqual(str(caught.exception), message)

    def test_result_and_send_failures(self) -> None:
        self._fails(lambda: make_result(self.conn, "custom", None),
                    "custom failed: known failure")
        self._fails(lambda: check_sent(self.conn, "custom", 0),
                    "custom failed: known failure")
        self.assertIsNone(check_sent(self.conn, "custom", 1))
        for method, native in (
            ("exec_", "PQexec"), ("exec_params", "PQexecParams"),
            ("send_query", "PQsendQuery"),
            ("send_query_params", "PQsendQueryParams"),
        ):
            getattr(self.lib, native).return_value = 0
            args = (b"select 1", None) if "params" in method else (b"select 1",)
            with self.subTest(method=method):
                self._fails(lambda: getattr(self.conn, method)(*args),
                            f"{method} failed: known failure")

    def test_consume_and_integer_returns(self) -> None:
        for value in (0, 2):
            self.lib.PQconsumeInput.return_value = value
            self._fails(self.conn.consume_input, "consume_input failed: known failure")
        self.lib.PQconsumeInput.return_value = 1
        self.assertIsNone(self.conn.consume_input())
        self.lib.PQisBusy.return_value = 7
        self.assertEqual(self.conn.is_busy(), 7)
        self.lib.PQisnonblocking.return_value = 8
        self.assertEqual(self.conn.nonblocking, 8)
        self.lib.PQgetResult.return_value = None
        self.assertIsNone(self.conn.get_result())

    def test_nonblocking_and_flush_branches(self) -> None:
        self.lib.PQsetnonblocking.return_value = -1
        self._fails(lambda: setattr(self.conn, "nonblocking", 1),
                    "nonblocking failed: known failure")
        for value in (0, 1):
            self.lib.PQsetnonblocking.return_value = value
            self.conn.nonblocking = 1
        self.lib.PQflush.return_value = -1
        self._fails(self.conn.flush, "flush failed: known failure")
        for value in (0, 1):
            self.lib.PQflush.return_value = value
            self.assertEqual(self.conn.flush(), value)

    def test_closed_validation_order(self) -> None:
        self.conn.finish()
        for name in ("exec_params", "send_query_params"):
            self._fails(lambda: getattr(self.conn, name)(b"select 1", None),
                        "the connection is closed")
            with self.assertRaises(ValueError) as caught:
                getattr(self.conn, name)(b"select $1", [b"1"], [23, 23])
            self.assertEqual(str(caught.exception),
                             "got 1 param_values but 2 param_types")
            with self.assertRaises(TypeError) as caught:
                getattr(self.conn, name)("select 1", None)
            self.assertEqual(str(caught.exception), "bytes expected, got str")
        for name in ("exec_", "send_query"):
            self._fails(lambda: getattr(self.conn, name)("select 1"),
                        "the connection is closed")
        self._fails(lambda: setattr(self.conn, "nonblocking", 1),
                    "the connection is closed")
