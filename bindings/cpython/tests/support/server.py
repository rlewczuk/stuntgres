"""Server mode: the stuntgres wire server, a pre-declared database per test."""
from __future__ import annotations

import base64
import glob
import hashlib
import json
import os
import shutil
import subprocess
import time

from .libpq import run

USER = "stuntgres"
PASSWORD = "stuntgres"
POOL = 64
ITERATIONS = 4096          # the PBKDF2 cost of the build tag stuntgres_reduced_kdf
START_SECONDS = 60.0
NAMES = tuple(f"t{i:03d}" for i in range(POOL))


def _b64(data: bytes) -> str:
    return base64.b64encode(data).decode("ascii").rstrip("=")


def user_record(salt: bytes) -> str:
    """Return the user-file line granting USER every database of the pool."""
    key = hashlib.pbkdf2_hmac("sha256", PASSWORD.encode(), salt, ITERATIONS, 32)
    return (f"{USER}:$pbkdf2-sha256$i={ITERATIONS}${_b64(salt)}${_b64(key)}:"
            f"{','.join(NAMES)}\n")


def sweep(build_dir: str) -> None:
    """Kill servers and remove work directories left by runners that are gone."""
    for workdir in glob.glob(os.path.join(build_dir, "server-*")):
        try:
            os.kill(int(workdir.rsplit("-", 1)[1]), 0)
            continue
        except ProcessLookupError:
            pass
        except (PermissionError, ValueError):
            continue
        try:
            with open(os.path.join(workdir, "pid"), encoding="utf-8") as fh:
                pid = int(json.load(fh)["pid"])
            with open(f"/proc/{pid}/cmdline", "rb") as fh:
                argv = fh.read().split(b"\0")
            if os.path.join(workdir, "users").encode() in argv:
                os.kill(pid, 9)
        except (OSError, ValueError, KeyError):
            pass
        shutil.rmtree(workdir, ignore_errors=True)


class Backend:
    """Own a wire server and hand out fresh databases from its rolling pool."""

    def __init__(self, build_dir: str, repo_root: str) -> None:
        """Configure build paths without starting a server."""
        self.repo_root = repo_root
        self.build_dir = build_dir
        self.binary = os.path.join(build_dir, "stuntgres")
        self.workdir = os.path.join(build_dir, f"server-{os.getpid()}")
        self.port = 0
        self._proc: subprocess.Popen[bytes] | None = None
        self._used = 0

    def start(self) -> None:
        """Build and start the server, rolling back partial startup on failure."""
        try:
            sweep(self.build_dir)
            run("go", "build", "-tags", "stuntgres_reduced_kdf", "-o", self.binary,
                "./cmd/stuntgres", timeout=900.0, cwd=self.repo_root)
            os.makedirs(self.workdir, exist_ok=True)
            userfile = os.path.join(self.workdir, "users")
            flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC
            with open(os.open(userfile, flags, 0o600), "w", encoding="utf-8") as fh:
                fh.write(user_record(os.urandom(16)))
            self._spawn()
        except BaseException:
            self.stop()
            raise

    def _spawn(self) -> None:
        self._kill()
        out_path = os.path.join(self.workdir, "out.log")
        pid_path = os.path.join(self.workdir, "pid")
        with open(out_path, "wb") as out:
            self._proc = subprocess.Popen(
                [self.binary, "serve", "-l", "127.0.0.1:0",
                 "-u", os.path.join(self.workdir, "users"), "-p", pid_path],
                stdout=out, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL,
            )
        deadline = time.monotonic() + START_SECONDS
        while True:
            with open(out_path, encoding="utf-8", errors="replace") as fh:
                for line in fh:
                    if line.endswith("\n") and '"server started"' in line:
                        self.port = int(json.loads(line)["address"].rsplit(":", 1)[1])
                        self._used = 0
                        return
            if self._proc.poll() is not None or time.monotonic() > deadline:
                with open(out_path, encoding="utf-8", errors="replace") as fh:
                    text = fh.read().strip()
                try:
                    self._kill()
                except BaseException:
                    pass
                raise RuntimeError(f"the stuntgres server did not start: {text}")
            time.sleep(0.005)

    def acquire(self) -> str:
        """Return connection options for the next fresh database."""
        if self._used == POOL:
            self._spawn()
        name = NAMES[self._used]
        self._used += 1
        return (f"host=127.0.0.1 port={self.port} dbname={name} user={USER}"
                f" password={PASSWORD} sslmode=disable")

    def release(self, conninfo: str) -> None:
        """Do nothing: a database is never handed out twice."""

    def _kill(self) -> None:
        proc = self._proc
        if proc is None:
            return
        for _ in range(2):
            try:
                proc.kill()
                break
            except ProcessLookupError:
                break
            except BaseException:
                pass
        for attempt in range(2):
            try:
                proc.wait(timeout=5.0)
            except BaseException:
                if attempt == 1:
                    raise
            else:
                self._proc = None
                return

    def stop(self) -> None:
        """Attempt bounded, retryable cleanup without raising, even on interrupts."""
        try:
            self._kill()
        except BaseException:
            pass
        for _ in range(2):
            try:
                shutil.rmtree(self.workdir, ignore_errors=True)
                break
            except BaseException:
                pass
