from __future__ import annotations

import ctypes
import os
import signal
import threading
from typing import NamedTuple

from .. import errors as e

ENV_LIBSPQ = "STUNTGRES_LIBSPQ"
ENV_TEST_LIBPQ = "_STUNTGRES_TEST_LIBPQ"
BUNDLED: str = os.path.join(
    os.path.dirname(os.path.dirname(os.path.abspath(__file__))),
    "_lib",
    "libspq.so",
)
FORK_MESSAGE = (
    "libspq cannot be used in a process forked after the library was loaded"
)


class Loaded(NamedTuple):
    """Hold the shared native handle and the identity of its loading process."""

    cdll: ctypes.CDLL
    pydll: ctypes.PyDLL
    path: str
    flavor: str
    pid: int


_lock = threading.Lock()
_loaded: Loaded | None = None


def load() -> Loaded:
    """Load the native library once, rejecting use in a forked child."""
    global _loaded

    state = _loaded
    if state is None:
        with _lock:
            state = _loaded
            if state is None:
                state = _loaded = _load_locked()
    if state.pid != os.getpid():
        raise e.InterfaceError(FORK_MESSAGE)
    return state


def _resolve() -> tuple[list[str], str, str]:
    test = os.environ.get(ENV_TEST_LIBPQ)
    if test:
        paths = test.split(os.pathsep)
        return paths[:-1], paths[-1], "libpq"

    path = os.environ.get(ENV_LIBSPQ)
    if path:
        if not os.path.isabs(path):
            raise e.InterfaceError(
                f"{ENV_LIBSPQ} must be an absolute path, got {path!r}"
            )
        if not os.path.isfile(path):
            raise e.InterfaceError(f"{ENV_LIBSPQ} names a missing file: {path!r}")
        return [], path, "libspq"
    if os.path.isfile(BUNDLED):
        return [], BUNDLED, "libspq"
    raise e.InterfaceError(
        f"libspq not found: set {ENV_LIBSPQ} to the absolute path of libspq.so "
        f"or install it as {BUNDLED}"
    )


def _load_locked() -> Loaded:
    deps, path, flavor = _resolve()
    old = signal.pthread_sigmask(signal.SIG_BLOCK, signal.valid_signals())
    try:
        for dep in deps:
            ctypes.CDLL(dep)
        cdll = ctypes.CDLL(path)
    except OSError as exc:
        raise e.InterfaceError(f"cannot load {path!r}: {exc}") from None
    finally:
        signal.pthread_sigmask(signal.SIG_SETMASK, old)
    pydll = ctypes.PyDLL(path, handle=cdll._handle)
    return Loaded(cdll, pydll, path, flavor, os.getpid())


def loaded_pid() -> int | None:
    """Return the loading process ID without loading the native library."""
    return None if _loaded is None else _loaded.pid
