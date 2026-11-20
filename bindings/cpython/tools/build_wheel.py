#!/usr/bin/env python3
"""Build the stuntgres wheel: the package plus libspq.so, standard library only.

    python3 bindings/cpython/tools/build_wheel.py --libspq PATH --out DIR

writes DIR/stuntgres-<version>-py3-none-<platform>.whl, removes older stuntgres
wheels from DIR and prints the path of the new one. The module is also the
PEP 517 build backend of bindings/cpython (pyproject.toml), so that
'pip install bindings/cpython' builds the same wheel.
"""
from __future__ import annotations

import argparse
import base64
import csv
import glob
import hashlib
import io
import os
import re
import sys
import zipfile
from typing import Any, Sequence

HERE = os.path.dirname(os.path.abspath(__file__))
if HERE not in sys.path:
    sys.path.insert(0, HERE)

import elfneeds  # noqa: E402

ROOT = os.path.dirname(HERE)
REPO = os.path.dirname(os.path.dirname(ROOT))
DEFAULT_LIBSPQ = os.path.join(REPO, "build", "libspq", "lib", "libspq.so")
PACKAGE = "stuntgres"
LIBRARY = "stuntgres/_lib/libspq.so"
# Fixed time stamp of every member: the same input gives the same wheel.
STAMP = (2020, 1, 1, 0, 0, 0)
GENERATOR = "stuntgres build_wheel"
_FIELD = r'^{}\s*=\s*"([^"]*)"\s*$'


class BuildError(Exception):
    """The wheel cannot be built; the text says why."""


def read_metadata(root: str) -> dict[str, str]:
    """Name, version, description and requires-python of pyproject.toml.

    The version must equal stuntgres/_version.py, which is its one source.
    """
    with open(os.path.join(root, "pyproject.toml"), encoding="utf-8") as fh:
        text = fh.read()
    found = {}
    for key in ("name", "version", "description", "requires-python"):
        match = re.search(_FIELD.format(re.escape(key)), text, re.M)
        if match is None:
            raise BuildError(f"pyproject.toml has no {key}")
        found[key] = match.group(1)
    with open(os.path.join(root, PACKAGE, "_version.py"), encoding="utf-8") as fh:
        match = re.search(_FIELD.format("__version__"), fh.read(), re.M)
    if match is None:
        raise BuildError("stuntgres/_version.py has no __version__")
    if match.group(1) != found["version"]:
        raise BuildError(
            f"version mismatch: stuntgres/_version.py says {match.group(1)},"
            f" pyproject.toml says {found['version']}"
        )
    return found


def package_files(root: str) -> list[str]:
    """The files of the package, as sorted paths relative to `root`."""
    found = []
    top = os.path.join(root, PACKAGE)
    for directory, names, files in os.walk(top):
        names[:] = sorted(n for n in names if n not in ("__pycache__", "_lib"))
        for name in sorted(files):
            if name.endswith((".pyc", ".pyo")):
                continue
            path = os.path.relpath(os.path.join(directory, name), root)
            found.append(path.replace(os.sep, "/"))
    return sorted(found)


def metadata_text(meta: dict[str, str]) -> str:
    return (
        "Metadata-Version: 2.1\n"
        f"Name: {meta['name']}\n"
        f"Version: {meta['version']}\n"
        f"Summary: {meta['description']}\n"
        f"Requires-Python: {meta['requires-python']}\n"
    )


def wheel_text(tag: str) -> str:
    return (
        "Wheel-Version: 1.0\n"
        f"Generator: {GENERATOR}\n"
        "Root-Is-Purelib: false\n"
        f"Tag: py3-none-{tag}\n"
    )


def _digest(data: bytes) -> str:
    raw = hashlib.sha256(data).digest()
    return "sha256=" + base64.urlsafe_b64encode(raw).rstrip(b"=").decode("ascii")


def _add(
    archive: zipfile.ZipFile, name: str, data: bytes, record: list[Any], mode: int
) -> None:
    info = zipfile.ZipInfo(name, STAMP)
    info.compress_type = zipfile.ZIP_DEFLATED
    info.external_attr = (0o100000 | mode) << 16
    archive.writestr(info, data)
    record.append((name, _digest(data), str(len(data))))


def build(libspq: str, out_dir: str, root: str = ROOT) -> str:
    """Write the wheel into `out_dir` and return its path."""
    if not os.path.isfile(libspq):
        raise BuildError(f"{libspq} not found: run 'make libspq' first")
    meta = read_metadata(root)
    try:
        tag = elfneeds.platform_tag(libspq)
    except elfneeds.ElfError as exc:
        raise BuildError(str(exc)) from None
    stem = f"{meta['name']}-{meta['version']}"
    info_dir = f"{stem}.dist-info"
    os.makedirs(out_dir, exist_ok=True)
    for old in glob.glob(os.path.join(out_dir, f"{meta['name']}-*.whl")):
        os.remove(old)
    path = os.path.join(out_dir, f"{stem}-py3-none-{tag}.whl")
    partial = path + ".part"
    record: list[Any] = []
    try:
        with zipfile.ZipFile(partial, "w", zipfile.ZIP_DEFLATED) as archive:
            for name in package_files(root):
                with open(os.path.join(root, name), "rb") as fh:
                    _add(archive, name, fh.read(), record, 0o644)
            with open(libspq, "rb") as fh:
                _add(archive, LIBRARY, fh.read(), record, 0o755)
            _add(archive, f"{info_dir}/METADATA", metadata_text(meta).encode(),
                 record, 0o644)
            _add(archive, f"{info_dir}/WHEEL", wheel_text(tag).encode(), record, 0o644)
            record.append((f"{info_dir}/RECORD", "", ""))
            text = io.StringIO()
            csv.writer(text, lineterminator="\n").writerows(record)
            info = zipfile.ZipInfo(f"{info_dir}/RECORD", STAMP)
            info.compress_type = zipfile.ZIP_DEFLATED
            info.external_attr = (0o100000 | 0o644) << 16
            archive.writestr(info, text.getvalue().encode("utf-8"))
        os.replace(partial, path)
    finally:
        if os.path.exists(partial):
            os.remove(partial)
    return path


def verify(path: str) -> list[str]:
    """Check every member of a wheel against its RECORD; return the names."""
    try:
        with zipfile.ZipFile(path) as archive:
            names = archive.namelist()
            record_name = [n for n in names if n.endswith(".dist-info/RECORD")]
            if len(record_name) != 1:
                raise BuildError(
                    f"{path}: expected one RECORD, found {len(record_name)}"
                )
            rows = list(csv.reader(
                io.StringIO(archive.read(record_name[0]).decode()), strict=True
            ))
            if any(len(row) != 3 for row in rows):
                raise BuildError(f"{path}: RECORD rows must have three fields")
            if [row[0] for row in rows] != names:
                raise BuildError(f"{path}: RECORD does not list the members in order")
            for name, digest, size in rows:
                if name == record_name[0]:
                    if digest or size:
                        raise BuildError(f"{path}: RECORD must not hash itself")
                    continue
                data = archive.read(name)
                if digest != _digest(data) or size != str(len(data)):
                    raise BuildError(f"{path}: {name} does not match RECORD")
    except (OSError, zipfile.BadZipFile, csv.Error, UnicodeError) as exc:
        raise BuildError(f"{path}: {exc}") from exc
    return names


# PEP 517 hooks: pip calls them with bindings/cpython as the current directory.

def _libspq_setting(config_settings: Any) -> str:
    chosen = (config_settings or {}).get("libspq") or os.environ.get("STUNTGRES_LIBSPQ")
    return os.path.abspath(chosen) if chosen else DEFAULT_LIBSPQ


def get_requires_for_build_wheel(config_settings: Any = None) -> list[str]:
    return []


def build_wheel(
    wheel_directory: str, config_settings: Any = None, metadata_directory: Any = None
) -> str:
    try:
        path = build(_libspq_setting(config_settings), wheel_directory, os.getcwd())
    except BuildError as exc:
        raise SystemExit(f"build_wheel: {exc}") from None
    return os.path.basename(path)


def build_sdist(sdist_directory: str, config_settings: Any = None) -> str:
    raise SystemExit(
        "build_wheel: no source distribution: the wheel carries a native library"
        " built by 'make libspq'"
    )


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="build_wheel.py", description="Build the stuntgres wheel."
    )
    parser.add_argument("--libspq", default=DEFAULT_LIBSPQ)
    parser.add_argument("--out", default=os.path.join(REPO, "build", "cpython", "dist"))
    args = parser.parse_args(argv)
    try:
        path = build(args.libspq, args.out)
        verify(path)
    except (BuildError, OSError) as exc:
        print(f"build_wheel: {exc}", file=sys.stderr)
        return 1
    print(path)
    return 0


if __name__ == "__main__":
    sys.exit(main())
