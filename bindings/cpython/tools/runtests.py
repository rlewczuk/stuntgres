#!/usr/bin/env python3
"""Test runner of bindings/cpython: the only way its tests are run."""
from __future__ import annotations

import argparse
import os
import signal
import sys
import unittest
import warnings
from typing import Any, Iterator, Sequence

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
REPO = os.path.dirname(os.path.dirname(ROOT))
BUILD = os.path.join(REPO, "build", "cpython")
MODES = ("unit", "oracle", "server", "native")
EXIT_OK, EXIT_FAILED, EXIT_USAGE, EXIT_NO_START, EXIT_NO_TESTS = 0, 1, 2, 3, 4
EXIT_INTERRUPTED = 130


def parse(argv: Sequence[str] | None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        prog="runtests.py", description="Run the tests of bindings/cpython."
    )
    parser.add_argument("--mode", required=True, choices=MODES)
    parser.add_argument("selectors", nargs="*", metavar="selector")
    return parser.parse_args(argv)


def clean_environment() -> None:
    """Drop the variables a libpq or the loader would read from the caller."""
    for key in list(os.environ):
        if key.startswith("PG") or key in ("STUNTGRES_LIBSPQ", "_STUNTGRES_TEST_LIBPQ"):
            del os.environ[key]


def prepare_build_dir() -> None:
    os.makedirs(BUILD, exist_ok=True)
    ignore = os.path.join(BUILD, ".gitignore")
    if not os.path.exists(ignore):
        with open(ignore, "w", encoding="ascii") as fh:
            fh.write("*\n")


def load(selectors: Sequence[str]) -> unittest.TestSuite:
    loader = unittest.TestLoader()
    if not selectors:
        return loader.discover(
            os.path.join(ROOT, "tests"), pattern="test_*.py", top_level_dir=ROOT
        )
    names = [s if s.startswith("tests.") else "tests." + s for s in selectors]
    return loader.loadTestsFromNames(names)


def flatten(suite: unittest.TestSuite) -> Iterator[unittest.TestCase]:
    for item in suite:
        if isinstance(item, unittest.TestSuite):
            yield from flatten(item)
        else:
            yield item


def wanted(test: unittest.TestCase, mode: str) -> bool:
    cls = type(test)
    if mode == "unit" and getattr(cls, "needs", "nothing") != "nothing":
        return False
    modes = getattr(cls, "modes", None)
    return modes is None or mode in modes


def select(suite: unittest.TestSuite, mode: str) -> unittest.TestSuite:
    return unittest.TestSuite(t for t in flatten(suite) if wanted(t, mode))


def _terminate(signum: int, frame: Any) -> None:
    raise KeyboardInterrupt


def main(argv: Sequence[str] | None = None) -> int:
    args = parse(argv)
    sys.path.insert(0, ROOT)
    clean_environment()
    unraisable: list[str] = []

    def record(info: Any) -> None:
        what = info.err_msg or "Exception ignored in"
        unraisable.append(
            f"{what} {info.object!r}: {info.exc_type.__name__}: {info.exc_value}"
        )

    sys.unraisablehook = record
    signal.signal(signal.SIGTERM, _terminate)
    warnings.simplefilter("error")
    backend: Any = None
    try:
        if args.mode != "unit":
            try:
                prepare_build_dir()
                from tests.support import backends

                backend = backends.start(args.mode, BUILD, REPO)
            except Exception as exc:
                print(
                    f"runtests: cannot start {args.mode} mode: {exc}", file=sys.stderr
                )
                return EXIT_NO_START
        suite = select(load(args.selectors), args.mode)
        if suite.countTestCases() == 0:
            print("runtests: no tests selected", file=sys.stderr)
            return EXIT_NO_TESTS
        runner = unittest.TextTestRunner(
            stream=sys.stderr, verbosity=0, warnings="error"
        )
        result = runner.run(suite)
    except KeyboardInterrupt:
        print("runtests: interrupted", file=sys.stderr)
        return EXIT_INTERRUPTED
    finally:
        if backend is not None:
            backend.stop()
    for line in unraisable:
        print(f"runtests: {line}", file=sys.stderr)
    if unraisable or not result.wasSuccessful():
        return EXIT_FAILED
    return EXIT_OK


if __name__ == "__main__":
    sys.exit(main())
