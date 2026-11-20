from __future__ import annotations

import os
import signal
import tempfile
import threading
import time
import unittest
from types import SimpleNamespace
from unittest import mock

from stuntgres import errors
from stuntgres.pq import _loader


class LoaderTest(unittest.TestCase):
    """Exercise lazy loading with fake handles, never native libraries."""

    def setUp(self) -> None:
        """Isolate cached state, environment, native constructors and signal mask."""
        saved = _loader._loaded
        self.addCleanup(setattr, _loader, "_loaded", saved)
        _loader._loaded = None
        environment = mock.patch.dict(os.environ, {}, clear=False)
        environment.start()
        self.addCleanup(environment.stop)
        os.environ.pop("STUNTGRES_LIBSPQ", None)
        os.environ.pop("_STUNTGRES_TEST_LIBPQ", None)
        original_mask = signal.pthread_sigmask(signal.SIG_BLOCK, [])
        self.addCleanup(signal.pthread_sigmask, signal.SIG_SETMASK, original_mask)
        self.paths: list[str] = []
        self.cdll = SimpleNamespace(_handle=7)
        self.pydll = SimpleNamespace()
        self.cdll_mock = mock.Mock(side_effect=self._fake_cdll)
        self.pydll_mock = mock.Mock(return_value=self.pydll)
        for name, fake in (("CDLL", self.cdll_mock), ("PyDLL", self.pydll_mock)):
            patcher = mock.patch.object(_loader.ctypes, name, fake)
            patcher.start()
            self.addCleanup(patcher.stop)

    def _fake_cdll(self, path: str) -> SimpleNamespace:
        self.paths.append(path)
        return self.cdll

    def _seam(self) -> None:
        os.environ["_STUNTGRES_TEST_LIBPQ"] = "/a/libpq.so.5"

    def _run_threads(self, count: int) -> list[_loader.Loaded]:
        results: list[_loader.Loaded | None] = [None] * count
        failures: list[BaseException | None] = [None] * count
        barrier = threading.Barrier(count + 1, timeout=5)

        def worker(index: int) -> None:
            try:
                barrier.wait()
                results[index] = _loader.load()
            except BaseException as exc:
                failures[index] = exc

        threads = [
            threading.Thread(target=worker, args=(index,), daemon=True)
            for index in range(count)
        ]
        for thread in threads:
            thread.start()
        try:
            barrier.wait()
        finally:
            deadline = time.monotonic() + 5
            for thread in threads:
                thread.join(max(0, deadline - time.monotonic()))
        self.assertFalse(any(thread.is_alive() for thread in threads))
        for failure in failures:
            if failure is not None:
                raise failure
        for result in results:
            self.assertIsNotNone(result)
        return [result for result in results if result is not None]

    def test_not_found(self) -> None:
        """Missing configuration reports the installation and environment choices."""
        with mock.patch.object(_loader, "BUNDLED", "/nonexistent/_lib/libspq.so"):
            with self.assertRaises(errors.InterfaceError) as caught:
                _loader.load()
        self.assertEqual(
            str(caught.exception),
            "libspq not found: set STUNTGRES_LIBSPQ to the absolute path of "
            "libspq.so or install it as /nonexistent/_lib/libspq.so",
        )
        self.cdll_mock.assert_not_called()
        self.pydll_mock.assert_not_called()

    def test_relative_path(self) -> None:
        """The production override must name an absolute path."""
        os.environ["STUNTGRES_LIBSPQ"] = "relative/libspq.so"
        with self.assertRaises(errors.InterfaceError) as caught:
            _loader.load()
        self.assertEqual(
            str(caught.exception),
            "STUNTGRES_LIBSPQ must be an absolute path, got 'relative/libspq.so'",
        )
        self.cdll_mock.assert_not_called()

    def test_missing_file(self) -> None:
        """A missing production override is diagnosed before native loading."""
        os.environ["STUNTGRES_LIBSPQ"] = "/nonexistent/libspq.so"
        with self.assertRaises(errors.InterfaceError) as caught:
            _loader.load()
        self.assertEqual(
            str(caught.exception),
            "STUNTGRES_LIBSPQ names a missing file: '/nonexistent/libspq.so'",
        )
        self.cdll_mock.assert_not_called()

    def test_loads_libspq(self) -> None:
        """An existing override creates both wrappers around one native handle."""
        with tempfile.NamedTemporaryFile() as library:
            os.environ["STUNTGRES_LIBSPQ"] = library.name
            loaded = _loader.load()
            self.assertIsInstance(loaded, _loader.Loaded)
            self.assertEqual(loaded.path, library.name)
            self.assertEqual(loaded.flavor, "libspq")
            self.assertEqual(loaded.pid, os.getpid())
            self.assertEqual(self.paths, [library.name])
            self.pydll_mock.assert_called_once_with(library.name, handle=7)
        self.assertIs(loaded.cdll, self.cdll)
        self.assertIs(loaded.pydll, self.pydll)
        self.assertEqual(_loader.loaded_pid(), os.getpid())

    def test_bundled(self) -> None:
        """An existing bundled library is used without environment overrides."""
        with tempfile.NamedTemporaryFile() as library:
            with mock.patch.object(_loader, "BUNDLED", library.name):
                loaded = _loader.load()
            self.assertEqual(loaded.path, library.name)
            self.assertEqual(loaded.flavor, "libspq")
            self.assertEqual(self.paths, [library.name])

    def test_seam(self) -> None:
        """The test seam wins and opens dependencies in their specified order."""
        os.environ["_STUNTGRES_TEST_LIBPQ"] = os.pathsep.join(
            ["/a/dep1", "/a/dep2", "/a/libpq.so.5"]
        )
        os.environ["STUNTGRES_LIBSPQ"] = "/nonexistent/x"
        loaded = _loader.load()
        self.assertEqual(self.paths, ["/a/dep1", "/a/dep2", "/a/libpq.so.5"])
        self.assertEqual(loaded.flavor, "libpq")
        self.assertEqual(loaded.path, "/a/libpq.so.5")
        self.pydll_mock.assert_called_once_with("/a/libpq.so.5", handle=7)

    def test_signals_blocked_and_restored(self) -> None:
        """All blockable signals are masked only while opening the library."""
        self._seam()
        original = signal.pthread_sigmask(signal.SIG_BLOCK, [])
        observed: list[set[signal.Signals]] = []

        def record_mask(path: str) -> SimpleNamespace:
            observed.append(signal.pthread_sigmask(signal.SIG_BLOCK, []))
            return self._fake_cdll(path)

        self.cdll_mock.side_effect = record_mask
        _loader.load()
        self.assertEqual(
            observed,
            [set(signal.valid_signals()) - {signal.SIGKILL, signal.SIGSTOP}],
        )
        self.assertEqual(signal.pthread_sigmask(signal.SIG_BLOCK, []), original)

    def test_load_error(self) -> None:
        """An opening error restores signals and leaves initialization retryable."""
        self._seam()
        original = signal.pthread_sigmask(signal.SIG_BLOCK, [])
        self.cdll_mock.side_effect = OSError("boom")
        with self.assertRaises(errors.InterfaceError) as caught:
            _loader.load()
        self.assertEqual(str(caught.exception), "cannot load '/a/libpq.so.5': boom")
        self.assertTrue(caught.exception.__suppress_context__)
        self.assertEqual(signal.pthread_sigmask(signal.SIG_BLOCK, []), original)
        self.assertIsNone(_loader._loaded)
        self.pydll_mock.assert_not_called()
        self.cdll_mock.side_effect = self._fake_cdll
        loaded = _loader.load()
        self.assertEqual(loaded.path, "/a/libpq.so.5")
        self.assertEqual(loaded.flavor, "libpq")
        self.assertIs(_loader._loaded, loaded)
        self.assertEqual(self.cdll_mock.call_count, 2)

    def test_idempotent(self) -> None:
        """Repeated loads return the same cached object without reopening it."""
        self._seam()
        first = _loader.load()
        self.assertIs(_loader.load(), first)
        self.cdll_mock.assert_called_once_with("/a/libpq.so.5")

    def test_threads(self) -> None:
        """Eight simultaneous callers share one initialization and result."""
        self._seam()
        results = self._run_threads(8)
        self.assertEqual(len(results), 8)
        for result in results:
            self.assertIs(result, results[0])
        self.cdll_mock.assert_called_once_with("/a/libpq.so.5")

    def test_worker_thread(self) -> None:
        """Initial loading works outside the main thread."""
        self._seam()
        results = self._run_threads(1)
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].path, "/a/libpq.so.5")
        self.assertEqual(results[0].pid, os.getpid())
        self.assertIs(_loader._loaded, results[0])
        self.cdll_mock.assert_called_once_with("/a/libpq.so.5")

    def test_fork_rule(self) -> None:
        """A cached library belonging to another process must never be reused."""
        _loader._loaded = _loader.Loaded(
            None, None, "/x", "libspq", os.getpid() + 1
        )
        with self.assertRaises(errors.InterfaceError) as caught:
            _loader.load()
        self.assertEqual(
            str(caught.exception),
            "libspq cannot be used in a process forked after the library was loaded",
        )
        self.cdll_mock.assert_not_called()
        self.pydll_mock.assert_not_called()

    def test_loaded_pid_before(self) -> None:
        """The PID query does not trigger loading."""
        self.assertIsNone(_loader.loaded_pid())
        self.cdll_mock.assert_not_called()
        self.pydll_mock.assert_not_called()

    def test_bundled_path(self) -> None:
        """The default path is absolute and inside the package's library directory."""
        self.assertTrue(_loader.BUNDLED.endswith("/stuntgres/_lib/libspq.so"))
        self.assertTrue(os.path.isabs(_loader.BUNDLED))
