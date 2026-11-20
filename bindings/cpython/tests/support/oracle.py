"""Oracle mode: the pinned PostgreSQL image in a container, a database per test."""
from __future__ import annotations

import itertools
import os
import subprocess
import time

from .libpq import IMAGE, run
from .raw import RawConn

DATABASE = "stuntgres_reference"
USER = "stuntgres"
PASSWORD = "stuntgres"
SERVER_ARGS = (
    "-c", "max_prepared_transactions=100",
    "-c", "log_line_prefix=timeout-oracle|%p|%c|%e|",
    "-c", "track_commit_timestamp=off",
)
LABEL = "stuntgres.cpython.pid"
START_SECONDS = 120.0
FACTS = "180006|UTF8|C|C|100"
FACTS_SQL = (
    "SELECT current_setting('server_version_num'), current_setting('server_encoding'),"
    " datcollate, datctype, current_setting('max_prepared_transactions')"
    " FROM pg_database WHERE datname = current_database()"
)


def sweep() -> None:
    """Remove containers left by runners that no longer exist."""
    listing = run(
        "docker", "ps", "-a", "--filter", f"label={LABEL}",
        "--format", '{{.Names}} {{.Label "' + LABEL + '"}}',
    )
    for line in listing.splitlines():
        name, pid = line.split()
        try:
            os.kill(int(pid), 0)
        except ProcessLookupError:
            run("docker", "rm", "-f", "-v", name)
        except PermissionError:
            pass


class Backend:
    """Own the pinned oracle container and its isolated test databases."""

    def __init__(self, build_dir: str, repo_root: str) -> None:
        self.name = f"stuntgres-cpython-{os.getpid()}"
        self.port = 0
        self._admin: RawConn | None = None
        self._numbers = itertools.count(1)

    def start(self) -> None:
        """Start the container and verify its prescribed PostgreSQL facts."""
        sweep()
        try:
            run(
                "docker", "run", "-d", "--rm", "--name", self.name,
                "--label", f"{LABEL}={os.getpid()}",
                "-e", f"POSTGRES_DB={DATABASE}",
                "-e", f"POSTGRES_USER={USER}",
                "-e", f"POSTGRES_PASSWORD={PASSWORD}",
                "-e", "POSTGRES_INITDB_ARGS=--locale=C --encoding=UTF8",
                "-p", "127.0.0.1::5432", IMAGE, *SERVER_ARGS,
            )
            deadline = time.monotonic() + START_SECONDS
            probe = ["docker", "exec", self.name, "pg_isready", "-q",
                     "-h", "127.0.0.1", "-U", USER, "-d", DATABASE]
            while subprocess.run(probe, stdout=subprocess.DEVNULL,
                                 stderr=subprocess.DEVNULL,
                                 stdin=subprocess.DEVNULL).returncode != 0:
                if time.monotonic() > deadline:
                    raise RuntimeError(
                        f"the oracle container was not ready in {START_SECONDS:.0f} s"
                    )
                time.sleep(0.1)
            facts = run("docker", "exec", self.name, "psql", "-X", "-At",
                        "-h", "127.0.0.1", "-U", USER, "-d", DATABASE, "-c", FACTS_SQL)
            if facts != FACTS:
                raise RuntimeError(f"oracle configuration is {facts}, want {FACTS}")
            mapping = run("docker", "port", self.name, "5432/tcp")
            self.port = int(mapping.splitlines()[0].rsplit(":", 1)[1])
            self._admin = RawConn(self._conninfo(DATABASE))
        except BaseException:
            self.stop()
            raise

    def _conninfo(self, dbname: str) -> str:
        return (f"host=127.0.0.1 port={self.port} dbname={dbname} user={USER}"
                f" password={PASSWORD} sslmode=disable")

    def acquire(self) -> str:
        """Create the next isolated database and return its connection string."""
        assert self._admin is not None
        name = f"t{next(self._numbers):05d}"
        self._admin.execute(f'CREATE DATABASE "{name}"')
        return self._conninfo(name)

    def release(self, conninfo: str) -> None:
        """Drop the acquired database, forcibly terminating its open sessions."""
        assert self._admin is not None
        name = conninfo.split(" dbname=", 1)[1].split(" ", 1)[0]
        self._admin.execute(f'DROP DATABASE "{name}" WITH (FORCE)')

    def stop(self) -> None:
        """Detach the admin and attempt bounded, best-effort container removal."""
        admin, self._admin = self._admin, None
        try:
            if admin is not None:
                admin.close()
        except Exception:
            pass
        finally:
            try:
                subprocess.run(
                    ["docker", "rm", "-f", "-v", self.name],
                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                    stdin=subprocess.DEVNULL, timeout=120.0,
                )
            except (OSError, subprocess.TimeoutExpired):
                pass
