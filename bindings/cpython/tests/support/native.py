"""Native test backend with a distinct in-process cluster per acquisition."""
from __future__ import annotations

from ctypes import create_string_buffer
import itertools
import os

from stuntgres.pq import _ffi


_hosts = itertools.count(1)


class Backend:
    """Publish libspq and allocate isolated cluster connection strings."""

    def __init__(self, build_dir: str, repo_root: str) -> None:
        """Store the repository root; native mode does not use build_dir."""
        self.repo_root = repo_root

    def start(self) -> None:
        """Publish the existing native library path without loading it."""
        path = os.path.join(
            self.repo_root, "build", "libspq", "lib", "libspq.so"
        )
        if not os.path.isfile(path):
            raise RuntimeError(f"{path} not found: run 'make libspq' first")
        os.environ["STUNTGRES_LIBSPQ"] = path

    def acquire(self) -> str:
        """Reserve a process-unique cluster name without opening a connection."""
        return f"host=t{next(_hosts):05d} port=5432 dbname=test user=test"

    def release(self, conninfo: str) -> None:
        """Drop the acquired cluster, reporting any remaining open connections."""
        host = conninfo.split("host=", 1)[1].split(" ", 1)[0]
        buf = create_string_buffer(256)
        if not _ffi.get().PQXclusterDrop(host.encode(), b"5432", buf, len(buf)):
            text = buf.value.decode("utf-8", "replace")
            raise RuntimeError(f"cluster {host} not dropped: {text}")

    def stop(self) -> None:
        """Do nothing: native mode has no service process to stop."""
