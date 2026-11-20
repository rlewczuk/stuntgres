"""What a shared object needs from the system: machine, libraries, glibc version.

Reads the ELF file itself (64-bit, little-endian), so the answer does not
depend on the host that runs the build.
"""
from __future__ import annotations

import re
import struct
from typing import NamedTuple

ARCHITECTURES = {62: "x86_64", 183: "aarch64"}
# The libraries glibc itself consists of; a wheel may rely on nothing else.
SYSTEM_LIBRARIES = frozenset({
    "libc.so.6", "libpthread.so.0", "libdl.so.2", "libm.so.6", "librt.so.1",
    "libresolv.so.2", "libutil.so.1", "ld-linux-x86-64.so.2",
    "ld-linux-aarch64.so.1",
})
# The oldest glibc a wheel is tagged for (the manylinux2014 baseline).
GLIBC_FLOOR = (2, 17)
# glibc version that understands DT_RELR (the marker GLIBC_ABI_DT_RELR).
GLIBC_RELR = (2, 36)

_SHT_DYNAMIC = 6
_SHT_GNU_VERNEED = 0x6FFFFFFE
_DT_NEEDED = 1
_GLIBC = re.compile(r"^GLIBC_(\d+)\.(\d+)(?:\.\d+)?$")


class ElfError(Exception):
    """The file is not a shared object this tool can describe."""


class Needs(NamedTuple):
    """The requirements of one shared object."""

    machine: str                    # "x86_64" or "aarch64"
    libraries: tuple[str, ...]      # DT_NEEDED entries, in file order
    versions: tuple[str, ...]       # symbol versions it needs, sorted, unique


def _cstring(data: bytes, start: int) -> str:
    end = data.index(b"\x00", start)
    return data[start:end].decode("ascii")


def read_needs(path: str) -> Needs:
    """Read machine, needed libraries and needed symbol versions of an ELF file."""
    with open(path, "rb") as fh:
        data = fh.read()
    if data[:4] != b"\x7fELF":
        raise ElfError(f"{path}: not an ELF file")
    if data[4:6] != b"\x02\x01":
        raise ElfError(f"{path}: not a 64-bit little-endian ELF file")
    e_type, e_machine = struct.unpack_from("<HH", data, 16)
    if e_type != 3:
        raise ElfError(f"{path}: not a shared object (ELF type {e_type})")
    machine = ARCHITECTURES.get(e_machine)
    if machine is None:
        raise ElfError(f"{path}: unsupported machine {e_machine}")
    (shoff,) = struct.unpack_from("<Q", data, 40)
    shentsize, shnum = struct.unpack_from("<HH", data, 58)
    sections = []
    for index in range(shnum):
        base = shoff + index * shentsize
        sh_type = struct.unpack_from("<I", data, base + 4)[0]
        offset, size, link, info = struct.unpack_from("<QQII", data, base + 24)
        sections.append((sh_type, offset, size, link, info))
    libraries: list[str] = []
    versions: set[str] = set()
    for sh_type, offset, size, link, info in sections:
        if sh_type == _SHT_DYNAMIC:
            strings = sections[link][1]
            for entry in range(offset, offset + size, 16):
                tag, value = struct.unpack_from("<qQ", data, entry)
                if tag == _DT_NEEDED:
                    libraries.append(_cstring(data, strings + value))
        elif sh_type == _SHT_GNU_VERNEED:
            strings = sections[link][1]
            need = offset
            for _ in range(info):
                _ver, count, _file, aux, next_need = struct.unpack_from(
                    "<HHIII", data, need
                )
                item = need + aux
                for _ in range(count):
                    _hash, _flags, _other, name, next_item = struct.unpack_from(
                        "<IHHII", data, item
                    )
                    versions.add(_cstring(data, strings + name))
                    item += next_item
                need += next_need
    return Needs(machine, tuple(libraries), tuple(sorted(versions)))


def glibc_version(needs: Needs) -> tuple[int, int]:
    """The oldest glibc that can load the object, by its symbol versions."""
    found = GLIBC_FLOOR
    for name in needs.versions:
        if name == "GLIBC_PRIVATE":
            raise ElfError("the library uses private glibc symbols (GLIBC_PRIVATE)")
        if name == "GLIBC_ABI_DT_RELR":
            found = max(found, GLIBC_RELR)
            continue
        match = _GLIBC.match(name)
        if match is not None:
            found = max(found, (int(match.group(1)), int(match.group(2))))
    return found


def platform_tag(path: str) -> str:
    """The wheel platform tag of a shared object: manylinux_<major>_<minor>_<arch>."""
    needs = read_needs(path)
    foreign = [name for name in needs.libraries if name not in SYSTEM_LIBRARIES]
    if foreign:
        raise ElfError(
            f"{path}: needs {', '.join(foreign)}; a wheel may rely only on glibc"
        )
    major, minor = glibc_version(needs)
    return f"manylinux_{major}_{minor}_{needs.machine}"
