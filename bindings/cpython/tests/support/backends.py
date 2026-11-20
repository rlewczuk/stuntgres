"""Start the database backend of a runner mode."""
from __future__ import annotations

import importlib
import os
from typing import Any

from tests import support

from . import libpq

MODULES = {"oracle": "oracle", "server": "server", "native": "native"}


def start(mode: str, build_dir: str, repo_root: str) -> Any:
    """Start the backend of `mode`, publish it in tests.support and return it."""
    if mode not in MODULES:
        raise ValueError(f"unknown mode {mode!r}")
    if mode in ("oracle", "server"):
        pgpass = os.path.join(build_dir, "pgpass")
        with open(os.open(pgpass, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600), "w"):
            pass
        os.environ["PGPASSFILE"] = pgpass
        os.environ["_STUNTGRES_TEST_LIBPQ"] = libpq.ensure(build_dir)
    module = importlib.import_module("tests.support." + MODULES[mode])
    backend = module.Backend(build_dir, repo_root)
    backend.start()
    support.mode = mode
    support.backend = backend
    return backend
