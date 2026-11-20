"""Backend selection and the pinned, lazily loaded reference library."""
from __future__ import annotations

import os
import re
import select
import signal
import subprocess
import sys
import time
import unittest

from stuntgres import pq
from stuntgres.errors import InterfaceError
from stuntgres.pq import _ffi
from tests import support
from tests.support import backends, libpq


class StarterUnitTest(unittest.TestCase):
    """Check the reference image and mode validation without loading a library."""

    def test_reference_image(self) -> None:
        """Keep the Python image pin equal to Go's pin and the recorded release."""
        root = os.path.dirname(os.path.dirname(os.path.dirname(os.path.dirname(
            os.path.abspath(__file__)
        ))))
        with open(os.path.join(root, "reference", "fixture", "fixture.go"),
                  encoding="utf-8") as source:
            text = source.read()
        self.assertEqual(
            re.findall(r'^const referenceImage = "([^"]+)"$', text, re.M),
            [libpq.IMAGE],
        )
        self.assertEqual(
            libpq.IMAGE,
            "postgres:18.6-bookworm@sha256:"
            "afc7e2d441324c0388fa80c3d24f733b4194a4eb7f47dd8ee2b08eb1a24a647c",
        )

    def test_unknown_mode(self) -> None:
        """Reject an unsupported mode with the complete prescribed diagnostic."""
        with self.assertRaises(ValueError) as caught:
            backends.start("bogus", "/tmp", "/tmp")
        self.assertEqual(str(caught.exception), "unknown mode 'bogus'")


class LoadedLibraryTest(support.LibraryTestCase):
    """Check the real reference library without requiring a database connection."""

    @support.only_modes("oracle", "server")
    def test_loaded_library(self) -> None:
        """Expose the pinned libpq release and its recorded symbol capabilities."""
        self.assertEqual(pq.version(), 180006)
        self.assertTrue(pq.has_function("PQsetChunkedRowsMode"))
        self.assertTrue(pq.has_function("SPQclosePrepared"))
        self.assertFalse(pq.has_function("PQXversion"))
        self.assertFalse(pq.has_function("nosuch"))
        self.assertEqual(_ffi.get().flavor, "libpq")

    @support.only_modes("oracle", "server")
    def test_lazy_load_in_a_fresh_process(self) -> None:
        """Import without mapping libpq or creating another Python thread."""
        source_root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
        env = os.environ.copy()
        previous = env.get("PYTHONPATH")
        env["PYTHONPATH"] = (
            source_root + os.pathsep + previous if previous else source_root
        )
        code = '''\
import threading
from stuntgres import pq

def report() -> None:
    """Print the library mapping state and live Python thread count."""
    with open("/proc/self/maps", encoding="utf-8") as maps:
        print("libpq.so.5.18" in maps.read(), threading.active_count())

report()
pq.version()
report()
'''
        child = subprocess.run(
            [sys.executable, "-c", code], env=env, stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, timeout=10.0,
        )
        self.assertEqual(child.returncode, 0, child.stderr)
        self.assertEqual(child.stderr, "")
        self.assertEqual(child.stdout, "False 1\nTrue 1\n")

    @support.only_modes("oracle", "server")
    def test_forked_child_is_refused(self) -> None:
        """Refuse inherited library use and bound all pipe and child cleanup waits."""
        pq.version()
        read_fd, write_fd = os.pipe()
        pid: int | None = None
        reaped = False
        deadline = time.monotonic() + 10.0
        try:
            pid = os.fork()
            if pid == 0:
                try:
                    os.close(read_fd)
                    try:
                        _ffi.get()
                    except InterfaceError as exc:
                        os.write(write_fd, str(exc).encode("utf-8"))
                finally:
                    try:
                        os.close(write_fd)
                    finally:
                        os._exit(0)
            os.close(write_fd)
            write_fd = -1
            chunks: list[bytes] = []
            while True:
                remaining = deadline - time.monotonic()
                self.assertGreater(remaining, 0, "forked child pipe timed out")
                self.assertTrue(
                    support.is_readable(read_fd, remaining),
                    "forked child pipe timed out",
                )
                chunk = os.read(read_fd, 4096)
                if not chunk:
                    break
                chunks.append(chunk)
            while True:
                waited, status = os.waitpid(pid, os.WNOHANG)
                if waited == pid:
                    reaped = True
                    break
                remaining = deadline - time.monotonic()
                self.assertGreater(remaining, 0, "forked child did not exit")
                select.select([], [], [], min(0.01, remaining))
            self.assertEqual(status, 0)
            self.assertEqual(
                b"".join(chunks).decode("utf-8"),
                "libspq cannot be used in a process forked after the library was loaded",
            )
        finally:
            os.close(read_fd)
            if write_fd != -1:
                os.close(write_fd)
            if pid is not None and not reaped:
                try:
                    os.kill(pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                cleanup_deadline = time.monotonic() + 5.0
                while True:
                    waited, _ = os.waitpid(pid, os.WNOHANG)
                    if waited == pid:
                        break
                    remaining = cleanup_deadline - time.monotonic()
                    if remaining <= 0:
                        self.fail("forked child could not be reaped after SIGKILL")
                    select.select([], [], [], min(0.01, remaining))
