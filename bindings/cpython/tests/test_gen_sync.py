"""Exercise the sync generator without importing either of the binding twins."""

import runpy
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

TOOL = Path(__file__).resolve().parents[1] / "tools" / "gen_sync.py"
TWINS = ("connection", "cursor", "server_cursor", "copy")


class SyncGeneratorTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.render = staticmethod(runpy.run_path(str(TOOL))["render"])

    def run_module(self, source):
        rendered = self.render("fixture_async.py", source)
        namespace = {}
        exec(compile(rendered, "fixture.py", "exec", dont_inherit=True), namespace)
        return namespace

    def test_promoted_suite_keeps_continuations_and_literals(self):
        namespace = self.run_module(
            'def result():\n'
            '    if True:  # ASYNC\n'
            '        return "only asyncio"\n'
            '    else:\n'
            '      class Label:\n'
            '          @staticmethod\n'
            '          def get():\n'
            '              return f"await {{AsyncCopy}} {1!r}"\n'
            '      number = (\n'
            '1\n'
            '      )\n'
            '    # Aligned with the marker, but not a suite delimiter.\n'
            '      total = number + \\\n'
            '2\n'
            '      text = """await AsyncCursor\n'
            '  # ASYNC\n'
            'a\u2028b\n'
            ' closing line  """\n'
            '      return total, text, b"await Copy\\x00", Label.get()\n'
        )
        self.assertEqual(namespace["result"](), (
            3,
            "await AsyncCursor\n  # ASYNC\na\u2028b\n closing line  ",
            b"await Copy\x00",
            "await {AsyncCopy} 1",
        ))

    def test_promoted_statement_uses_indentation_before_a_bare_backslash(self):
        namespace = self.run_module(
            'def result():\n'
            '    if True:  # ASYNC\n'
            '        return 2\n'
            '    else:\n'
            '        if False:\n'
            '            return 0\n'
            '        \\\n'
            '     \\\n'
            '    return 1\n'
            '    \\\n'
            '    return 3\n'
            '\n'
            'def first():\n'
            '    if True:  # ASYNC\n'
            '        return 2\n'
            '    else:\n'
            '        \\\n'
            '    return 7\n'
            '\n'
            'if True:  # ASYNC\n'
            '    module_result = 2\n'
            'else:\n'
            '    \\\n'
            '  module_result = 11\n'
        )
        self.assertEqual(namespace["result"](), 1)
        self.assertEqual(namespace["first"](), 7)
        self.assertEqual(namespace["module_result"], 11)

    def test_translates_binding_syntax_but_not_runtime_text(self):
        namespace = self.run_module('''\
"""A fixture (asyncio)."""
if True:  # ASYNC
    import asyncio
else:
    import threading

async def wait_async(value):
    return value * 2

class AsyncCursor:
    def __init__(self):
        self.lock = asyncio.Lock()
        self.values = iter((1, 3))

    async def __aenter__(self):
        self.lock.acquire()
        return self

    async def __aexit__(self, *exc):
        self.lock.release()

    def __aiter__(self):
        return self

    async def __anext__(self):
        value = next(self.values, None)
        if value is None:
            raise StopAsyncIteration
        return value

async def run(cursor: "AsyncCursor"):
    """Use the async context manager via 'async with'."""
    values = []
    async with cursor:
        async for value in cursor:
            values.append(await \\
                    wait_async(value))
    return values, "async context manager", b"wait_async"

async def fail():
    raise ValueError("await completion")
''')
        cursor = namespace["Cursor"]()
        self.assertEqual(namespace["run"](cursor), ([2, 6], "async context manager", b"wait_async"))
        self.assertFalse(cursor.lock.locked())
        self.assertEqual(namespace["run"].__annotations__["cursor"], "AsyncCursor")
        self.assertEqual(namespace["run"].__doc__, "Use the context manager via 'with'.")
        self.assertEqual(namespace["__doc__"], "A fixture (blocking).")
        with self.assertRaises(ValueError) as caught:
            namespace["fail"]()
        self.assertEqual(str(caught.exception), "await completion")

    def test_formatted_values_translate_without_rewriting_literal_text(self):
        namespace = self.run_module('''\
async def wait_async(value):
    return value

class AsyncCursor:
    wait_async = 7
    wait_async·value = 8

async def text(marker):
    obj = AsyncCursor()
    return (
        f"é await {{Copy}} {await wait_async(obj.wait_async):>{await wait_async(3)}} / {marker!r}"
        rf" \\n{{AsyncCursor}} {AsyncCursor.__name__}"
    )

async def multiline():
    return f"""await {(
        await wait_async(9)
    )}
  # ASYNC"""

async def unicode_attribute():
    return f"await {await wait_async(AsyncCursor().wait_async·value)}"
''')
        self.assertEqual(namespace["text"]("await"), "é await {Copy}   7 / 'await' \\n{AsyncCursor} Cursor")
        self.assertEqual(namespace["multiline"](), "await 9\n  # ASYNC")
        self.assertEqual(namespace["unicode_attribute"](), "await 8")

    def fixture(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        root = Path(directory.name)
        tools = root / "tools"
        tools.mkdir()
        script = tools / TOOL.name
        shutil.copyfile(TOOL, script)
        package = root / "stuntgres"
        package.mkdir()
        for name in TWINS:
            (package / f"{name}_async.py").write_bytes(
                f'async def value():\r\n    return "{name} é"\r\n'.encode("utf-8")
            )
        return script, package

    def cli(self, script, *args):
        return subprocess.run(
            [sys.executable, "-I", str(script), *args],
            capture_output=True, text=True, timeout=5,
        )

    def targets(self, package):
        return {name: (package / f"{name}.py").read_bytes() for name in TWINS}

    def test_check_compares_exact_bytes_without_writing(self):
        script, package = self.fixture()
        generated = self.cli(script)
        self.assertEqual(generated.returncode, 0, generated.stderr)
        expected = self.targets(package)
        target = package / "cursor.py"
        self.assertNotIn(b"\r", expected["cursor"])
        target.write_bytes(expected["cursor"].replace(b"\n", b"\r\n"))
        drifted = self.targets(package)
        checked = self.cli(script, "--check")
        self.assertEqual(checked.returncode, 1, checked.stderr)
        self.assertIn("cursor.py is stale", checked.stderr)
        self.assertEqual(self.targets(package), drifted)

        generated = self.cli(script)
        self.assertEqual(generated.returncode, 0, generated.stderr)
        self.assertEqual(self.targets(package), expected)
        clean = self.cli(script, "--check")
        self.assertEqual(clean.returncode, 0, clean.stderr)
        target.unlink()
        missing = self.cli(script, "--check")
        self.assertEqual(missing.returncode, 1, missing.stderr)
        self.assertIn("cursor.py is missing", missing.stderr)
        self.assertFalse(target.exists())

    def test_invalid_last_output_leaves_all_targets_unchanged(self):
        script, package = self.fixture()
        initial = {name: f"keep {name}\r\n".encode() for name in TWINS}
        for name, data in initial.items():
            (package / f"{name}.py").write_bytes(data)
        # AST parsing alone also accepts the duplicate arguments after translation.
        text = "async def f(AsyncCursor, Cursor):\n    return AsyncCursor\n"
        (package / "copy_async.py").write_text(text, encoding="utf-8")
        failed = self.cli(script)
        self.assertEqual(failed.returncode, 2, failed.stderr)
        self.assertIn("copy_async.py:1: invalid rendered source", failed.stderr)
        self.assertIn("duplicate argument", failed.stderr)
        self.assertEqual(self.targets(package), initial)

    def test_invalid_last_input_encoding_leaves_all_targets_unchanged(self):
        script, package = self.fixture()
        initial = {name: f"keep {name}\r\n".encode() for name in TWINS}
        for name, data in initial.items():
            (package / f"{name}.py").write_bytes(data)
        for encoding, diagnostic in (
            ("no_such_encoding", "invalid source encoding"),
            ("latin-1", "source encoding must be UTF-8"),
        ):
            with self.subTest(encoding=encoding):
                text = f'# coding: {encoding}\rreturn "é"\r'
                (package / "copy_async.py").write_bytes(text.encode("utf-8"))
                failed = self.cli(script)
                self.assertEqual(failed.returncode, 2, failed.stderr)
                self.assertIn(f"copy_async.py:1: {diagnostic}", failed.stderr)
                self.assertEqual(self.targets(package), initial)

    def test_reports_malformed_markers_and_unsupported_source(self):
        script, package = self.fixture()
        source = package / "server_cursor_async.py"
        cases = (
            ("if True:  # ASYNC\n    pass\n", "requires an explicit else block"),
            ("if True:  # ASYNC\n    pass\nelif True:\n    pass\n", "requires an explicit else block"),
            ("if True:  # ASYNC\n    pass\nelse: pass\n", "else must be an indented block"),
            ("if True: pass  # ASYNC\nelse:\n    pass\n", "misplaced # ASYNC marker"),
            ("if 1:  # ASYNC\n    pass\nelse:\n    pass\n", "misplaced # ASYNC marker"),
            ("def f():  # ASYNC\n    return 3\n", "misplaced # ASYNC marker"),
            ('''\
if True:  # ASYNC
    if True:  # ASYNC
        pass
    else:
        pass
else:
    pass
''', "nested # ASYNC blocks"),
            ('''\
if True:  # ASYNC
    pass
else:
    if True:  # ASYNC
        pass
    else:
        pass
''', "nested # ASYNC blocks"),
            ('''\
if True:  # ASYNC
    pass
else:
    result = f"{asyncio.sleep(0)}"
''', "unsupported async code in blocking suite"),
            ("async def f(xs):\n    return [x async for x in xs]\n", "async comprehension"),
            ("def f(x: AsyncIterable):\n    return x\n", "unsupported async code: AsyncIterable"),
            ("return 1\n", "invalid source"),
            ('''\
async def f():
    return f"{await wait_async()=}"
''', "translation would change formatted string literal text (debug field)"),
        )
        for text, diagnostic in cases:
            with self.subTest(diagnostic=diagnostic, text=text):
                source.write_text(text, encoding="utf-8")
                failed = self.cli(script, "--check")
                self.assertEqual(failed.returncode, 2, failed.stderr)
                self.assertRegex(failed.stderr, r"server_cursor_async\.py:\d+:")
                self.assertIn(diagnostic, failed.stderr)
                if "debug field" in diagnostic:
                    self.assertIn("use an explicit blocking branch", failed.stderr)

    def test_invalid_arguments(self):
        script, _ = self.fixture()
        failed = self.cli(script, "--nope")
        self.assertEqual(failed.returncode, 2, failed.stderr)
        self.assertIn("usage: gen_sync.py [--check]", failed.stderr)
