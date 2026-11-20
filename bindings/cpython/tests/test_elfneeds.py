"""Tests of tools/elfneeds.py: what a shared object needs."""
from __future__ import annotations

import os
import sys
import tempfile
import unittest
from typing import Any

from tests.elf_util import make_elf

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(ROOT, "tools"))

import elfneeds  # noqa: E402


class ElfNeedsTest(unittest.TestCase):
    def write(self, data: bytes) -> str:
        handle, path = tempfile.mkstemp(suffix=".so")
        self.addCleanup(os.remove, path)
        with os.fdopen(handle, "wb") as fh:
            fh.write(data)
        return path

    def tag(self, **kwargs: Any) -> str:
        return elfneeds.platform_tag(self.write(make_elf(**kwargs)))

    def refused(self, data: bytes, text: str) -> None:
        path = self.write(data)
        with self.assertRaises(elfneeds.ElfError) as caught:
            elfneeds.platform_tag(path)
        self.assertEqual(str(caught.exception), text.format(path=path))

    def test_read_needs(self) -> None:
        path = self.write(make_elf(
            needed=("libm.so.6", "libc.so.6"),
            versions={
                "libm.so.6": ("GLIBC_2.29",),
                "libc.so.6": ("GLIBC_2.34", "GLIBC_2.2.5", "GLIBC_2.34"),
            },
        ))
        self.assertEqual(
            elfneeds.read_needs(path),
            elfneeds.Needs(
                "x86_64", ("libm.so.6", "libc.so.6"),
                ("GLIBC_2.2.5", "GLIBC_2.29", "GLIBC_2.34"),
            ),
        )

    def test_constants(self) -> None:
        self.assertEqual(elfneeds.ARCHITECTURES, {62: "x86_64", 183: "aarch64"})
        self.assertEqual(elfneeds.GLIBC_FLOOR, (2, 17))
        self.assertEqual(elfneeds.GLIBC_RELR, (2, 36))
        self.assertEqual(
            sorted(elfneeds.SYSTEM_LIBRARIES),
            [
                "ld-linux-aarch64.so.1", "ld-linux-x86-64.so.2", "libc.so.6",
                "libdl.so.2", "libm.so.6", "libpthread.so.0", "libresolv.so.2",
                "librt.so.1", "libutil.so.1",
            ],
        )

    def test_platform_tag(self) -> None:
        self.assertEqual(self.tag(), "manylinux_2_34_x86_64")
        self.assertEqual(self.tag(machine=183), "manylinux_2_34_aarch64")
        cases = [
            (("GLIBC_2.2.5", "GLIBC_2.3.4"), "manylinux_2_17_x86_64"),
            (("GLIBC_2.17",), "manylinux_2_17_x86_64"),
            (("GLIBC_2.18",), "manylinux_2_18_x86_64"),
            (("GLIBC_2.4", "GLIBC_2.32", "GLIBC_2.3.2", "GLIBC_2.34"),
             "manylinux_2_34_x86_64"),
            (("GLIBC_2.9", "GLIBC_2.10"), "manylinux_2_17_x86_64"),
            (("GLIBC_2.28", "GLIBC_ABI_DT_RELR"), "manylinux_2_36_x86_64"),
            (("GLIBC_2.38", "GLIBC_ABI_DT_RELR"), "manylinux_2_38_x86_64"),
            (("GLIBC_3.1",), "manylinux_3_1_x86_64"),
            ((), "manylinux_2_17_x86_64"),
        ]
        for names, tag in cases:
            self.assertEqual(self.tag(versions={"libc.so.6": names}), tag, names)
        self.assertEqual(
            self.tag(
                needed=("libpthread.so.0", "libc.so.6"),
                versions={
                    "libpthread.so.0": ("GLIBC_2.30",), "libc.so.6": ("GLIBC_2.25",),
                },
            ),
            "manylinux_2_30_x86_64",
        )
        self.assertEqual(self.tag(needed=(), versions={}), "manylinux_2_17_x86_64")

    def test_refusals(self) -> None:
        self.refused(b"not an elf file", "{path}: not an ELF file")
        self.refused(
            b"\x7fELF\x01\x01" + b"\x00" * 60,
            "{path}: not a 64-bit little-endian ELF file",
        )
        self.refused(
            make_elf(elf_type=2), "{path}: not a shared object (ELF type 2)"
        )
        self.refused(make_elf(machine=3), "{path}: unsupported machine 3")
        self.refused(
            make_elf(needed=("libssl.so.3", "libc.so.6", "libz.so.1")),
            "{path}: needs libssl.so.3, libz.so.1; a wheel may rely only on glibc",
        )
        self.refused(
            make_elf(versions={"libc.so.6": ("GLIBC_2.34", "GLIBC_PRIVATE")}),
            "the library uses private glibc symbols (GLIBC_PRIVATE)",
        )

    def test_a_real_library(self) -> None:
        import _ctypes_test  # a small extension module of the standard library

        needs = elfneeds.read_needs(_ctypes_test.__file__)
        self.assertIn(needs.machine, ("x86_64", "aarch64"))
        self.assertIn("libc.so.6", needs.libraries)
        self.assertTrue(any(v.startswith("GLIBC_2.") for v in needs.versions))
        major, minor = elfneeds.glibc_version(needs)
        host = os.confstr("CS_GNU_LIBC_VERSION").split()[1].split(".")
        self.assertLessEqual((major, minor), (int(host[0]), int(host[1])))
