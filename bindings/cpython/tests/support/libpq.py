"""libpq 18 for oracle and server mode, copied out of the pinned image."""
from __future__ import annotations

import os
import platform
import subprocess

IMAGE = (
    "postgres:18.6-bookworm@sha256:"
    "afc7e2d441324c0388fa80c3d24f733b4194a4eb7f47dd8ee2b08eb1a24a647c"
)
FILES = ("liblber-2.5.so.0", "libldap-2.5.so.0", "libpq.so.5.18")
_TRIPLETS = {"x86_64": "x86_64-linux-gnu", "aarch64": "aarch64-linux-gnu"}


def run(*argv: str, timeout: float = 120.0, cwd: str | None = None) -> str:
    """Run a command quietly; return its stdout; raise RuntimeError when it fails."""
    try:
        proc = subprocess.run(
            argv, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=timeout,
            text=True, cwd=cwd, stdin=subprocess.DEVNULL,
        )
    except (OSError, subprocess.TimeoutExpired) as exc:
        raise RuntimeError(f"{argv[0]}: {exc}") from None
    if proc.returncode != 0:
        raise RuntimeError(
            f"{' '.join(argv[:3])} failed ({proc.returncode}): {proc.stderr.strip()}"
        )
    return proc.stdout.strip()


def ensure(build_dir: str) -> str:
    """Return the loader's test-seam value, extracting the libraries when needed."""
    dest = os.path.join(build_dir, "libpq18")
    stamp = os.path.join(dest, "image.txt")
    paths = [os.path.join(dest, name) for name in FILES]
    fresh = False
    if os.path.isfile(stamp) and all(os.path.isfile(p) for p in paths):
        with open(stamp, encoding="ascii") as fh:
            fresh = fh.read() == IMAGE
    if not fresh:
        triplet = _TRIPLETS[platform.machine()]
        os.makedirs(dest, exist_ok=True)
        container = run("docker", "create", IMAGE)
        try:
            for name, path in zip(FILES, paths):
                source = f"{container}:/usr/lib/{triplet}/{name}"
                run("docker", "cp", "-L", source, path)
        finally:
            run("docker", "rm", "-f", container)
        with open(stamp, "w", encoding="ascii") as fh:
            fh.write(IMAGE)
    return os.pathsep.join(paths)
