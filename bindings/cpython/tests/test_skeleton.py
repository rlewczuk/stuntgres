"""Behavioral coverage for the package skeleton and its test runner."""
from __future__ import annotations

import os
from pathlib import Path
import selectors
import signal
import subprocess
import sys
import textwrap
import unittest

import stuntgres

ROOT = Path(__file__).resolve().parents[1]
RUNNER = ROOT / "tools" / "runtests.py"


def _environment() -> dict[str, str]:
    environment = os.environ.copy()
    previous = environment.get("PYTHONPATH")
    environment["PYTHONPATH"] = str(ROOT) + (os.pathsep + previous if previous else "")
    return environment


def _run(*arguments: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, *arguments],
        capture_output=True,
        text=True,
        timeout=60,
        env=_environment(),
    )


def _reap(process: subprocess.Popen[str]) -> None:
    if process.poll() is None:
        process.kill()
    process.communicate(timeout=60)


class SkeletonTest(unittest.TestCase):
    """Exercise package metadata, import safety and runner outcomes."""

    def _module(self, name: str, source: str) -> str:
        path = ROOT / "tests" / (name + ".py")
        with path.open("x", encoding="utf-8") as stream:
            self.addCleanup(path.unlink)
            stream.write(textwrap.dedent(source))
        return name

    def test_version(self) -> None:
        """Expose the independently specified initial package version."""
        self.assertEqual(stuntgres.__version__, "0.1.0")

    def test_pyproject(self) -> None:
        """Publish the package name, version and minimum Python release."""
        lines = (ROOT / "pyproject.toml").read_text(encoding="utf-8").splitlines()
        self.assertIn('name = "stuntgres"', lines)
        self.assertIn('version = "0.1.0"', lines)
        self.assertIn('requires-python = ">=3.10"', lines)

    def test_import_is_free_of_side_effects(self) -> None:
        """Import without starting threads or mapping either native library."""
        result = _run(
            "-c",
            "import stuntgres\n"
            "import threading\n"
            "with open('/proc/self/maps', encoding='utf-8') as stream:\n"
            "    maps = stream.read()\n"
            "print(threading.active_count(), 'libpq' in maps or 'libspq' in maps)\n",
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, "1 False\n")

    def test_runner_selector(self) -> None:
        """Run one method through a dotted selector."""
        result = _run(
            str(RUNNER), "--mode", "unit", "test_skeleton.SkeletonTest.test_version"
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("Ran 1 test", result.stderr)

    def test_runner_usage(self) -> None:
        """Reject a mode outside the public command-line choices."""
        result = _run(str(RUNNER), "--mode", "bogus")
        self.assertEqual(result.returncode, 2, result.stderr)

    def test_runner_unknown_module(self) -> None:
        """Report a module import failure as a failed run."""
        result = _run(str(RUNNER), "--mode", "unit", "nosuch_module")
        self.assertEqual(result.returncode, 1, result.stderr)

    def test_runner_nothing_selected(self) -> None:
        """Silently filter library-dependent classes in unit mode."""
        result = _run(
            str(RUNNER), "--mode", "unit", "test_skeleton.NeedsLibraryProbe"
        )
        self.assertEqual(result.returncode, 4, result.stderr)
        self.assertEqual(result.stderr, "runtests: no tests selected\n")

    def test_runner_interrupted(self) -> None:
        """Translate SIGTERM during a blocked test into interruption status."""
        module = self._module(
            f"_block_{os.getpid()}",
            '''\
            """Provide a deterministic interruption point for the runner."""
            from __future__ import annotations
            import signal
            import unittest

            class BlockingTest(unittest.TestCase):
                """Wait for a signal after announcing readiness."""

                def test_block(self) -> None:
                    """Block until the parent interrupts this runner."""
                    print("BLOCKING", flush=True)
                    signal.pause()
            ''',
        )
        process = subprocess.Popen(
            [sys.executable, str(RUNNER), "--mode", "unit", module],
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            env=_environment(),
        )
        self.addCleanup(_reap, process)
        self.assertIsNotNone(process.stdout)
        assert process.stdout is not None
        with selectors.DefaultSelector() as readiness:
            readiness.register(process.stdout, selectors.EVENT_READ)
            self.assertTrue(readiness.select(timeout=60), "runner did not become ready")
            self.assertEqual(process.stdout.readline(), "BLOCKING\n")
        process.send_signal(signal.SIGTERM)
        _, stderr = process.communicate(timeout=60)
        self.assertEqual(process.returncode, 130, stderr)
        self.assertIn("runtests: interrupted", stderr)

    def test_runner_unraisable(self) -> None:
        """Fail the run when a finalizer reports an otherwise unraisable error."""
        module = self._module(
            f"_scratch_{os.getpid()}",
            '''\
            """Trigger an unraisable finalizer error during a test."""
            from __future__ import annotations
            import unittest

            class BrokenFinalizer:
                """Raise a recognizable error when released."""

                def __del__(self) -> None:
                    raise ValueError("in finalizer")

            class FinalizerTest(unittest.TestCase):
                """Exercise the runner's unraisable-error hook."""

                def test_finalizer(self) -> None:
                    """Release the object while the runner hook is installed."""
                    value = BrokenFinalizer()
                    del value
            ''',
        )
        result = _run(str(RUNNER), "--mode", "unit", module)
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("ValueError: in finalizer", result.stderr)


class NeedsLibraryProbe(unittest.TestCase):
    """Provide a discoverable class that unit selection must drop."""

    needs = "library"

    def test_dropped_in_unit_mode(self) -> None:
        """Keep the selection marker directly on the probe class."""
        self.assertIn("needs", vars(type(self)))
