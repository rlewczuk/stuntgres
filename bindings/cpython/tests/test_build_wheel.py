"""Tests of tools/build_wheel.py: the wheel builder."""
from __future__ import annotations

import csv
import errno
import io
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
import zipfile
from contextlib import redirect_stderr, redirect_stdout

from tests.elf_util import make_elf

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(ROOT, "tools"))

import build_wheel  # noqa: E402

WHEEL = "stuntgres-0.1.0-py3-none-manylinux_2_34_x86_64.whl"
INFO = "stuntgres-0.1.0.dist-info"
METADATA = (
    "Metadata-Version: 2.1\n"
    "Name: stuntgres\n"
    "Version: 0.1.0\n"
    "Summary: PEP 249 driver for the embedded stuntgres engine\n"
    "Requires-Python: >=3.10\n"
)
WHEEL_FILE = (
    "Wheel-Version: 1.0\n"
    "Generator: stuntgres build_wheel\n"
    "Root-Is-Purelib: false\n"
    "Tag: py3-none-manylinux_2_34_x86_64\n"
)


class BuildWheelTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.mkdtemp(prefix="stuntgres-wheel-")
        self.addCleanup(shutil.rmtree, self.tmp)
        self.lib = os.path.join(self.tmp, "libspq.so")
        with open(self.lib, "wb") as fh:
            fh.write(make_elf())
        self.out = os.path.join(self.tmp, "dist")

    def fake_root(self, version: str = "0.1.0", project: str = "0.1.0") -> str:
        root = os.path.join(self.tmp, "root")
        os.makedirs(os.path.join(root, "stuntgres", "_lib"))
        os.makedirs(os.path.join(root, "stuntgres", "sub", "__pycache__"))
        files = {
            "pyproject.toml": (
                '[project]\nname = "stuntgres"\n'
                f'version = "{project}"\n'
                'description = "PEP 249 driver for the embedded stuntgres engine"\n'
                'requires-python = ">=3.10"\n'
            ),
            "stuntgres/__init__.py": "from ._version import __version__\n",
            "stuntgres/_version.py": f'__version__ = "{version}"\n',
            "stuntgres/py.typed": "",
            "stuntgres/sub/b.py": "B = 2\n",
            "stuntgres/sub/a.py": "A = 1\n",
            "stuntgres/sub/__pycache__/a.cpython-312.pyc": "x",
            "stuntgres/stale.pyc": "x",
            "stuntgres/_lib/libspq.so": "an old copy that must not be packed",
        }
        for name, text in files.items():
            with open(os.path.join(root, name), "w", encoding="utf-8") as fh:
                fh.write(text)
        return root

    def test_metadata_of_the_source_tree(self) -> None:
        self.assertEqual(
            build_wheel.read_metadata(ROOT),
            {
                "name": "stuntgres", "version": "0.1.0",
                "description": "PEP 249 driver for the embedded stuntgres engine",
                "requires-python": ">=3.10",
            },
        )
        self.assertEqual(build_wheel.DEFAULT_LIBSPQ, os.path.join(
            os.path.dirname(os.path.dirname(ROOT)), "build", "libspq", "lib",
            "libspq.so",
        ))

    def test_wheel_of_a_small_tree(self) -> None:
        root = self.fake_root()
        path = build_wheel.build(self.lib, self.out, root)
        self.assertEqual(path, os.path.join(self.out, WHEEL))
        with zipfile.ZipFile(path) as archive:
            self.assertEqual(
                archive.namelist(),
                [
                    "stuntgres/__init__.py", "stuntgres/_version.py",
                    "stuntgres/py.typed", "stuntgres/sub/a.py", "stuntgres/sub/b.py",
                    "stuntgres/_lib/libspq.so", f"{INFO}/METADATA", f"{INFO}/WHEEL",
                    f"{INFO}/RECORD",
                ],
            )
            self.assertEqual(archive.read(f"{INFO}/METADATA").decode(), METADATA)
            self.assertEqual(archive.read(f"{INFO}/WHEEL").decode(), WHEEL_FILE)
            self.assertEqual(archive.read("stuntgres/_lib/libspq.so"), make_elf())
            record = archive.read(f"{INFO}/RECORD").decode().splitlines()
            self.assertEqual(
                record[3:5],
                [
                    "stuntgres/sub/a.py,"
                    "sha256=Bu289DNhZaJx5lJAJaZDnDyqMkb9B5bxFncieXB6UyU,6",
                    "stuntgres/sub/b.py,"
                    "sha256=N7i6c7XGaYZnKYj6qocK1ffcPqeEEigSn8gxLHxe9n8,6",
                ],
            )
            self.assertEqual(record[2], "stuntgres/py.typed,"
                             "sha256=47DEQpj8HBSa-_TImW-5JCeuQeRkm5NMpJWZG3hSuFU,0")
            self.assertEqual(record[-1], f"{INFO}/RECORD,,")
            modes = {i.filename: i.external_attr >> 16 for i in archive.infolist()}
            self.assertEqual(modes["stuntgres/_lib/libspq.so"], 0o100755)
            self.assertEqual(modes["stuntgres/sub/a.py"], 0o100644)
            self.assertEqual(
                {i.date_time for i in archive.infolist()}, {(2020, 1, 1, 0, 0, 0)}
            )
        self.assertEqual(len(build_wheel.verify(path)), 9)
        with open(path, "rb") as fh:
            first = fh.read()
        with open(os.path.join(self.out, "stuntgres-0.0.9-py3-none-any.whl"), "w"):
            pass
        build_wheel.build(self.lib, self.out, root)
        self.assertEqual(os.listdir(self.out), [WHEEL])
        with open(path, "rb") as fh:
            self.assertEqual(fh.read(), first)

    def test_wheel_of_the_source_tree_imports(self) -> None:
        path = build_wheel.build(self.lib, self.out)
        names = build_wheel.verify(path)
        self.assertEqual(names[-4:], [
            "stuntgres/_lib/libspq.so", f"{INFO}/METADATA", f"{INFO}/WHEEL",
            f"{INFO}/RECORD",
        ])
        self.assertIn("stuntgres/__init__.py", names)
        self.assertIn("stuntgres/py.typed", names)
        self.assertEqual([n for n in names if "__pycache__" in n or "tests/" in n], [])
        site = os.path.join(self.tmp, "site")
        with zipfile.ZipFile(path) as archive:
            archive.extractall(site)
        code = (
            "import sys; sys.path.insert(0, sys.argv[1]); import stuntgres, os;"
            " print(stuntgres.__version__,"
            " os.path.dirname(stuntgres.__file__) == os.path.join(sys.argv[1],"
            " 'stuntgres'), os.path.isfile(os.path.join(sys.argv[1], 'stuntgres',"
            " '_lib', 'libspq.so')))"
        )
        done = subprocess.run(
            [sys.executable, "-I", "-W", "error", "-c", code, site],
            capture_output=True, text=True, timeout=60, cwd=self.tmp,
        )
        self.assertEqual((done.returncode, done.stderr), (0, ""))
        self.assertEqual(done.stdout.strip(), "0.1.0 True True")

    def test_failures(self) -> None:
        missing = os.path.join(self.tmp, "nosuch.so")
        with self.assertRaises(build_wheel.BuildError) as caught:
            build_wheel.build(missing, self.out)
        self.assertEqual(
            str(caught.exception), f"{missing} not found: run 'make libspq' first"
        )
        with self.assertRaises(build_wheel.BuildError) as caught:
            build_wheel.build(self.lib, self.out, self.fake_root("0.2.0"))
        self.assertEqual(
            str(caught.exception),
            "version mismatch: stuntgres/_version.py says 0.2.0, pyproject.toml says"
            " 0.1.0",
        )
        with open(self.lib, "wb") as fh:
            fh.write(make_elf(needed=("libssl.so.3",)))
        with self.assertRaises(build_wheel.BuildError) as caught:
            build_wheel.build(self.lib, self.out)
        self.assertEqual(
            str(caught.exception),
            f"{self.lib}: needs libssl.so.3; a wheel may rely only on glibc",
        )
        self.assertFalse(os.path.exists(self.out) and os.listdir(self.out))

    def test_verify_detects_a_changed_member(self) -> None:
        path = build_wheel.build(self.lib, self.out, self.fake_root())
        changed = os.path.join(self.tmp, "changed.whl")
        with zipfile.ZipFile(path) as source, zipfile.ZipFile(changed, "w") as target:
            for info in source.infolist():
                data = source.read(info.filename)
                if info.filename == "stuntgres/sub/a.py":
                    data = b"A = 3\n"
                target.writestr(info, data)
        with self.assertRaises(build_wheel.BuildError) as caught:
            build_wheel.verify(changed)
        self.assertEqual(
            str(caught.exception),
            f"{changed}: stuntgres/sub/a.py does not match RECORD",
        )

    def test_command_line(self) -> None:
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            code = build_wheel.main(["--libspq", self.lib, "--out", self.out])
        self.assertEqual((code, err.getvalue()), (0, ""))
        self.assertEqual(out.getvalue(), os.path.join(self.out, WHEEL) + "\n")
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            code = build_wheel.main(["--libspq", self.lib + ".no", "--out", self.out])
        self.assertEqual((code, out.getvalue()), (1, ""))
        self.assertEqual(
            err.getvalue(),
            f"build_wheel: {self.lib}.no not found: run 'make libspq' first\n",
        )

    def test_build_backend_hooks(self) -> None:
        self.assertEqual(build_wheel.get_requires_for_build_wheel(), [])
        root = self.fake_root()
        here = os.getcwd()
        os.chdir(root)
        try:
            name = build_wheel.build_wheel(self.out, {"libspq": self.lib})
            self.assertEqual(name, WHEEL)
            self.assertTrue(os.path.isfile(os.path.join(self.out, WHEEL)))
            with self.assertRaises(SystemExit) as caught:
                build_wheel.build_wheel(self.out, {"libspq": self.lib + ".no"})
            self.assertEqual(
                str(caught.exception),
                f"build_wheel: {self.lib}.no not found: run 'make libspq' first",
            )
            with self.assertRaises(SystemExit) as caught:
                build_wheel.build_sdist(self.out)
            self.assertEqual(
                str(caught.exception),
                "build_wheel: no source distribution: the wheel carries a native"
                " library built by 'make libspq'",
            )
        finally:
            os.chdir(here)

    def test_pyproject_names_the_backend(self) -> None:
        with open(os.path.join(ROOT, "pyproject.toml"), encoding="utf-8") as fh:
            text = fh.read()
        self.assertIn(
            '\n[build-system]\nrequires = []\nbuild-backend = "build_wheel"\n'
            'backend-path = ["tools"]\n',
            text,
        )


class BuildWheelFailureTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.mkdtemp(prefix="stuntgres-wheel-failure-")
        self.addCleanup(shutil.rmtree, self.tmp)

    def record_archive(self, record: bytes) -> str:
        path = os.path.join(self.tmp, "malformed.whl")
        with zipfile.ZipFile(path, "w") as archive:
            archive.writestr(f"{INFO}/RECORD", record)
        return path

    def test_verify_non_zip(self) -> None:
        path = os.path.join(self.tmp, "not-a-wheel.whl")
        with open(path, "wb") as fh:
            fh.write(b"not a ZIP archive\n")
        with self.assertRaises(build_wheel.BuildError) as caught:
            build_wheel.verify(path)
        self.assertIsInstance(caught.exception.__cause__, zipfile.BadZipFile)
        self.assertEqual(str(caught.exception), f"{path}: File is not a zip file")

    def test_verify_invalid_record_utf8(self) -> None:
        path = self.record_archive(b"\xff")
        with self.assertRaises(build_wheel.BuildError) as caught:
            build_wheel.verify(path)
        cause = caught.exception.__cause__
        self.assertIsInstance(cause, UnicodeDecodeError)
        self.assertEqual(cause.encoding, "utf-8")
        self.assertEqual(cause.object, b"\xff")
        self.assertEqual(str(caught.exception), f"{path}: {cause}")

    def test_verify_malformed_csv(self) -> None:
        path = self.record_archive(b'"unterminated')
        with self.assertRaises(build_wheel.BuildError) as caught:
            build_wheel.verify(path)
        self.assertIsInstance(caught.exception.__cause__, csv.Error)
        self.assertEqual(str(caught.exception.__cause__), "unexpected end of data")
        self.assertEqual(str(caught.exception), f"{path}: unexpected end of data")

    def test_verify_wrong_width_record_rows(self) -> None:
        for record in (b"only-one-field\n", b"a,b\n", b"a,b,c,d\n", b"\n"):
            with self.subTest(record=record):
                path = self.record_archive(record)
                with self.assertRaises(build_wheel.BuildError) as caught:
                    build_wheel.verify(path)
                self.assertEqual(
                    str(caught.exception),
                    f"{path}: RECORD rows must have three fields",
                )

    def test_verify_missing_archive(self) -> None:
        path = os.path.join(self.tmp, "missing.whl")
        with self.assertRaises(build_wheel.BuildError) as caught:
            build_wheel.verify(path)
        cause = caught.exception.__cause__
        self.assertIsInstance(cause, FileNotFoundError)
        self.assertEqual(cause.errno, errno.ENOENT)
        self.assertEqual(cause.filename, path)
        self.assertEqual(str(caught.exception), f"{path}: {cause}")

    def test_command_line_output_directory_is_file(self) -> None:
        lib = os.path.join(self.tmp, "libspq.so")
        with open(lib, "wb") as fh:
            fh.write(make_elf())
        output = os.path.join(self.tmp, "dist")
        with open(output, "wb") as fh:
            fh.write(b"not a directory\n")
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            code = build_wheel.main(["--libspq", lib, "--out", output])
        self.assertEqual((code, out.getvalue()), (1, ""))
        diagnostic = err.getvalue()
        self.assertEqual(len(diagnostic.splitlines()), 1)
        self.assertTrue(diagnostic.startswith("build_wheel: "))
        self.assertIn(f"[Errno {errno.EEXIST}]", diagnostic)
        self.assertIn(output, diagnostic)
        self.assertTrue(diagnostic.endswith("\n"))
        self.assertNotIn("Traceback", diagnostic)
