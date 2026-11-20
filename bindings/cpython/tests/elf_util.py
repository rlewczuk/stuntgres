"""A minimal ELF shared object for the tests of the wheel tools."""
from __future__ import annotations

import struct
from typing import Mapping, Sequence


def make_elf(
    machine: int = 62,
    needed: Sequence[str] = ("libc.so.6",),
    versions: Mapping[str, Sequence[str]] | None = None,
    elf_type: int = 3,
) -> bytes:
    """Return the bytes of a 64-bit little-endian ELF file.

    It has a string table, a dynamic section with one DT_NEEDED entry per
    name in `needed`, and a version-needs section built from `versions`
    (library name -> version names). Nothing in it can be executed.
    """
    if versions is None:
        versions = {"libc.so.6": ("GLIBC_2.2.5", "GLIBC_2.34")}
    strings = bytearray(b"\x00")
    offsets: dict[str, int] = {}

    def name_offset(name: str) -> int:
        if name not in offsets:
            offsets[name] = len(strings)
            strings.extend(name.encode("ascii") + b"\x00")
        return offsets[name]

    dynamic = b"".join(struct.pack("<qQ", 1, name_offset(n)) for n in needed)
    dynamic += struct.pack("<qQ", 0, 0)
    verneed = b""
    files = list(versions.items())
    for index, (library, names) in enumerate(files):
        size = 16 + 16 * len(names)
        verneed += struct.pack(
            "<HHIII", 1, len(names), name_offset(library), 16,
            0 if index == len(files) - 1 else size,
        )
        for position, version in enumerate(names):
            verneed += struct.pack(
                "<IHHII", 0, 0, position + 2, name_offset(version),
                0 if position == len(names) - 1 else 16,
            )
    body = bytes(strings)
    strtab_at = 64
    dynamic_at = strtab_at + len(body)
    verneed_at = dynamic_at + len(dynamic)
    shoff = verneed_at + len(verneed)

    def section(kind: int, offset: int, size: int, link: int, info: int) -> bytes:
        return struct.pack("<IIQQQQIIQQ", 0, kind, 0, 0, offset, size, link, info, 1, 0)

    header = b"\x7fELF\x02\x01\x01" + b"\x00" * 9
    header += struct.pack(
        "<HHIQQQIHHHHHH", elf_type, machine, 1, 0, 0, shoff, 0, 64, 0, 0, 64, 4, 0
    )
    table = (
        section(0, 0, 0, 0, 0)
        + section(3, strtab_at, len(body), 0, 0)
        + section(6, dynamic_at, len(dynamic), 1, 0)
        + section(0x6FFFFFFE, verneed_at, len(verneed), 1, len(files))
    )
    return header + body + dynamic + verneed + table
