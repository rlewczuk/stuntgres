"""Support for the tests of bindings/cpython: cases, gates and bounded waits."""
from __future__ import annotations

import functools
import inspect
import itertools
import os
import select
import time
import unittest
from typing import Any, Callable, Generator

mode: str = "unit"
backend: Any = None

_names = itertools.count(1)


class LibraryTestCase(unittest.TestCase):
    """A test that needs the native library but no database."""

    needs = "library"


class DatabaseTestCase(LibraryTestCase):
    """A test with a database of its own; `self.conninfo` connects to it."""

    needs = "database"
    conninfo: str

    def setUp(self) -> None:
        super().setUp()
        self.conninfo = backend.acquire()
        self.addCleanup(backend.release, self.conninfo)


class AsyncDatabaseTestCase(unittest.IsolatedAsyncioTestCase):
    """The asyncio twin of DatabaseTestCase."""

    needs = "database"
    conninfo: str

    def setUp(self) -> None:
        super().setUp()
        self.conninfo = backend.acquire()
        self.addCleanup(backend.release, self.conninfo)


def _gate(
    reason: Callable[[], "str | None"],
) -> Callable[[Callable[..., Any]], Callable[..., Any]]:
    """Make a decorator that skips a test method when `reason()` returns a text."""

    def decorate(func: Callable[..., Any]) -> Callable[..., Any]:
        if inspect.iscoroutinefunction(func):
            @functools.wraps(func)
            async def async_wrapper(
                self: unittest.TestCase, *args: Any, **kwargs: Any
            ) -> Any:
                why = reason()
                if why is not None:
                    self.skipTest(why)
                return await func(self, *args, **kwargs)

            return async_wrapper

        @functools.wraps(func)
        def wrapper(self: unittest.TestCase, *args: Any, **kwargs: Any) -> Any:
            why = reason()
            if why is not None:
                self.skipTest(why)
            return func(self, *args, **kwargs)

        return wrapper

    return decorate


def only_modes(*modes: str) -> Callable[[Callable[..., Any]], Callable[..., Any]]:
    """Skip the decorated test method unless the runner's mode is one of `modes`."""

    def reason() -> "str | None":
        if mode in modes:
            return None
        return f"runs only in mode {', '.join(modes)}"

    return _gate(reason)


def requires_function(name: str) -> Callable[[Callable[..., Any]], Callable[..., Any]]:
    """Skip the decorated test method unless the loaded library has `name`."""

    def reason() -> "str | None":
        from stuntgres import pq

        if pq.has_function(name):
            return None
        return f"the loaded library has no {name}"

    return _gate(reason)


def unique_name(prefix: str = "n") -> str:
    """A name no other test of this run gets (for roles and other shared objects)."""
    return f"{prefix}_{os.getpid()}_{next(_names)}"


def conninfo_dict(conninfo: str) -> dict[str, str]:
    """The keyword=value pairs of a conninfo string that a backend made."""
    return dict(item.split("=", 1) for item in conninfo.split())


def is_readable(fileno: int, timeout: float) -> bool:
    """Wait at most `timeout` seconds; tell whether `fileno` became readable."""
    return bool(select.select([fileno], [], [], timeout)[0])


def wait_readable(fileno: int, timeout: float = 10.0) -> None:
    """Return when `fileno` is readable; fail the test after `timeout` seconds."""
    if not is_readable(fileno, timeout):
        raise AssertionError(f"descriptor {fileno} not readable within {timeout} s")


def _ready(fileno: int, wait: int, deadline: float) -> int:
    left = deadline - time.monotonic()
    if left <= 0:
        raise AssertionError("generator not finished within its time limit")
    r, w, _ = select.select(
        [fileno] if wait & 1 else [], [fileno] if wait & 2 else [], [], left
    )
    return (1 if r else 0) | (2 if w else 0)


def run_gen(gen: Generator[Any, Any, Any], fileno: int, timeout: float = 10.0) -> Any:
    """Drive a PQGen to its end without the waiting module; bounded by `timeout`."""
    deadline = time.monotonic() + timeout
    try:
        wait = next(gen)
        while True:
            wait = gen.send(_ready(fileno, wait, deadline))
    except StopIteration as stop:
        return stop.value
    finally:
        gen.close()


def run_gen_conn(gen: Generator[Any, Any, Any], timeout: float = 10.0) -> Any:
    """Drive a PQGenConn to its end without the waiting module."""
    deadline = time.monotonic() + timeout
    try:
        fileno, wait = next(gen)
        while True:
            fileno, wait = gen.send(_ready(fileno, wait, deadline))
    except StopIteration as stop:
        return stop.value
    finally:
        gen.close()
