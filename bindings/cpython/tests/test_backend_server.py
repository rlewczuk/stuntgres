"""Server authentication, rolling database isolation and cleanup effects."""
from __future__ import annotations

import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from contextlib import contextmanager
from pathlib import Path
from typing import Callable, Iterator
from unittest.mock import patch

from tests import support
from tests.support import server
from tests.support.raw import RawConn


class ServerRecordTest(unittest.TestCase):
    """Check the independently specified verifier and pool values."""

    def test_user_record(self) -> None:
        """Match the recorded zero-salt verifier and full grant line."""
        record = server.user_record(bytes(16))
        self.assertTrue(record.startswith(
            "stuntgres:$pbkdf2-sha256$i=4096$AAAAAAAAAAAAAAAAAAAAAA$"
            "2sbLJQcWpdJ/6HewQncqEPkQgOwXem1CS4M3aeGY9d8:t000,t001,"
        ))
        self.assertTrue(record.endswith(",t062,t063\n"))
        self.assertEqual(len(record), 419)

    def test_pool(self) -> None:
        """Keep all 64 predeclared database names within the specified range."""
        self.assertEqual(server.POOL, 64)
        self.assertEqual(server.NAMES[0], "t000")
        self.assertEqual(server.NAMES[-1], "t063")


class ServerBackendTest(support.DatabaseTestCase):
    """Exercise the real server using the shared libpq fixture."""

    modes = ("server",)

    def test_conninfo(self) -> None:
        """Expose the actual server endpoint and fixed connection options."""
        self.assertRegex(
            self.conninfo,
            r"^host=127\.0\.0\.1 port=\d+ dbname=t\d{3} user=stuntgres "
            r"password=stuntgres sslmode=disable$",
        )

    def test_connects(self) -> None:
        """Connect to the database acquired for this test."""
        conn = RawConn(self.conninfo)
        self.addCleanup(conn.close)
        name = support.conninfo_dict(self.conninfo)["dbname"]
        self.assertEqual(conn.execute("select current_database()"), [(name.encode(),)])

    def test_pool_rolls_over(self) -> None:
        """Restart the server before reusing isolated database names."""
        infos = [support.backend.acquire() for _ in range(70)]
        for info in infos:
            self.addCleanup(support.backend.release, info)
        fields = [support.conninfo_dict(info) for info in infos]
        self.assertGreaterEqual(len({item["port"] for item in fields}), 2)
        self.assertIn("t000", {item["dbname"] for item in fields})
        for info in infos[-3:]:
            conn = RawConn(info)
            try:
                self.assertEqual(
                    conn.execute("create table once (a int4 primary key)"), []
                )
            finally:
                conn.close()

    def test_wrong_password(self) -> None:
        """Preserve the server's exact password-authentication failure."""
        with self.assertRaises(RuntimeError) as caught:
            RawConn(self.conninfo.replace("password=stuntgres", "password=wrong"))
        self.assertTrue(str(caught.exception).endswith(
            'FATAL:  password authentication failed for user "stuntgres"'
        ))


def _once(operation: Callable, error: BaseException) -> Callable:
    pending = True

    def invoke(*args: object, **kwargs: object) -> object:
        nonlocal pending
        if pending:
            pending = False
            raise error
        return operation(*args, **kwargs)

    return invoke


class ServerCleanupTest(unittest.TestCase):
    """Inject faults but observe actual owned process and directory effects."""

    @contextmanager
    def owned(self) -> Iterator[tuple[server.Backend, subprocess.Popen[bytes]]]:
        """Provide a real child with independent bounded emergency cleanup."""
        with tempfile.TemporaryDirectory() as build:
            backend = server.Backend(build, build)
            Path(backend.workdir).mkdir()
            Path(backend.workdir, "owned").write_text("resource", encoding="utf-8")
            proc = subprocess.Popen(
                [sys.executable, "-c", "import select,sys; "
                 "ready=select.select([sys.stdin.buffer],[],[],30)[0]; "
                 "sys.stdin.buffer.read(1) if ready else None"],
                stdin=subprocess.PIPE, stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            backend._proc = proc
            try:
                yield backend, proc
            finally:
                if proc.stdin is not None:
                    proc.stdin.close()
                try:
                    subprocess.Popen.kill(proc)
                except ProcessLookupError:
                    pass
                subprocess.Popen.wait(proc, timeout=5.0)

    def stopped(self, backend: server.Backend, proc: subprocess.Popen[bytes]) -> None:
        """Assert cleanup effects without deriving them from the injected seam."""
        self.assertIsNotNone(proc.returncode)
        self.assertIsNotNone(proc.poll())
        self.assertFalse(os.path.exists(backend.workdir))

    def test_double_stop(self) -> None:
        """Remove owned resources and tolerate an already completed stop."""
        with self.owned() as (backend, proc):
            backend.stop()
            self.stopped(backend, proc)
            backend.stop()
            self.stopped(backend, proc)

    def test_transient_process_faults(self) -> None:
        """Complete real cleanup despite one failed or interrupted operation."""
        for method in ("kill", "wait"):
            for error in (OSError("transient"), KeyboardInterrupt()):
                with self.subTest(method=method, error=type(error).__name__):
                    with self.owned() as (backend, proc):
                        fault = _once(getattr(proc, method), error)
                        with patch.object(proc, method, fault):
                            backend.stop()
                        self.stopped(backend, proc)
                        backend.stop()
                        self.stopped(backend, proc)

    def test_interrupted_removal(self) -> None:
        """Finish removing the work directory after an interrupted removal."""
        with self.owned() as (backend, proc):
            with patch.object(server.shutil, "rmtree", _once(
                shutil.rmtree, KeyboardInterrupt()
            )):
                backend.stop()
            self.stopped(backend, proc)
            backend.stop()

    def test_persistent_removal_fault(self) -> None:
        """Reap the child despite removal failure and permit later removal."""
        for error in (OSError("denied"), KeyboardInterrupt()):
            with self.subTest(error=type(error).__name__):
                with self.owned() as (backend, proc):
                    with patch.object(server.shutil, "rmtree", side_effect=error):
                        backend.stop()
                    self.assertIsNotNone(proc.returncode)
                    self.assertIsNotNone(proc.poll())
                    self.assertTrue(Path(backend.workdir, "owned").is_file())
                    backend.stop()
                    self.stopped(backend, proc)

    def test_startup_preserves_original_exception(self) -> None:
        """Keep startup's original exception while cleaning partial resources."""
        for sentinel in (RuntimeError("startup sentinel"), KeyboardInterrupt()):
            for method in ("kill", "wait"):
                with self.subTest(error=type(sentinel).__name__, method=method):
                    with self.owned() as (backend, proc):
                        backend._proc = None

                        def fail_spawn() -> None:
                            backend._proc = proc
                            raise sentinel

                        with patch.object(server, "sweep"), \
                                patch.object(server, "run"), \
                                patch.object(backend, "_spawn", fail_spawn), \
                                patch.object(proc, method, _once(
                                    getattr(proc, method), KeyboardInterrupt()
                                )):
                            with self.assertRaises(type(sentinel)) as caught:
                                backend.start()
                        self.assertIs(caught.exception, sentinel)
                        self.stopped(backend, proc)
                        backend.stop()
                        self.stopped(backend, proc)

    def test_persistent_process_faults_remain_retryable(self) -> None:
        """Retain process ownership until a later stop can actually reap it."""
        for kill_fails in (False, True):
            with self.subTest(kill_fails=kill_fails):
                with self.owned() as (backend, proc):
                    with patch.object(proc, "wait", side_effect=OSError("wait denied")):
                        if kill_fails:
                            with patch.object(
                                proc, "kill", side_effect=KeyboardInterrupt()
                            ):
                                backend.stop()
                        else:
                            backend.stop()
                    self.assertFalse(os.path.exists(backend.workdir))
                    self.assertIsNone(proc.returncode)
                    self.assertIs(backend._proc, proc)
                    backend.stop()
                    self.stopped(backend, proc)
                    backend.stop()
                    self.stopped(backend, proc)

    def test_readiness_failure_preserves_diagnostics(self) -> None:
        """Keep real failed-child diagnostics despite persistent wait faults."""
        for error in (OSError("wait denied"), KeyboardInterrupt()):
            with self.subTest(error=type(error).__name__):
                with tempfile.TemporaryDirectory() as build:
                    backend = server.Backend(build, build)
                    binary = Path(backend.binary)
                    binary.write_text(
                        f"#!{sys.executable}\nimport sys\n"
                        "print('readiness sentinel', flush=True)\nsys.exit(7)\n",
                        encoding="utf-8",
                    )
                    binary.chmod(0o700)
                    try:
                        with patch.object(server, "sweep"), \
                                patch.object(server, "run"), \
                                patch.object(subprocess.Popen, "wait",
                                             side_effect=error):
                            with self.assertRaises(RuntimeError) as caught:
                                backend.start()
                        self.assertEqual(str(caught.exception),
                            "the stuntgres server did not start: readiness sentinel")
                    finally:
                        proc = backend._proc
                        if proc is not None:
                            try:
                                subprocess.Popen.kill(proc)
                            except ProcessLookupError:
                                pass
                            subprocess.Popen.wait(proc, timeout=5.0)
                        backend.stop()
