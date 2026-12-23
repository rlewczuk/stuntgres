import os
import signal
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


SCRIPT = Path(__file__).resolve().parents[1] / "test_memory"
ROOT = SCRIPT.parents[1]
ALLOCATE = "data = bytearray({} << 20)\nfor i in range(0, len(data), 4096): data[i] = 1\n"


class TestMemoryTests(unittest.TestCase):
    def start(self, code, *args, **variables):
        env = {k: v for k, v in os.environ.items() if not k.startswith("TEST_MEMORY_")}
        env.update(variables)
        return subprocess.Popen(
            [SCRIPT, sys.executable, "-c", code, *args], cwd=ROOT / "reference" / "roles",
            env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
        )

    def run_child(self, code, *args, **variables):
        process = self.start(code, *args, **variables)
        output, errors = process.communicate(timeout=60)
        return process.returncode, output, errors

    def test_passes_arguments_output_and_exit_code_through(self):
        self.assertEqual(self.run_child("import sys; print(sys.argv[1:])", "-test.v", "a b"),
                         (0, "['-test.v', 'a b']\n", ""))
        self.assertEqual(self.run_child("raise SystemExit(7)"), (7, "", ""))

    def test_fails_above_the_limit_and_names_the_package(self):
        code, _, errors = self.run_child(ALLOCATE.format(200), TEST_MEMORY_LIMIT_MB="100")
        self.assertEqual(code, 1)
        self.assertRegex(errors, r"^test_memory: reference/roles used 2\d\d MiB, limit 100 MiB")
        self.assertEqual(self.run_child(ALLOCATE.format(200), TEST_MEMORY_LIMIT_MB="400"), (0, "", ""))

    def test_keeps_the_exit_code_of_a_failed_child_above_the_limit(self):
        code, _, errors = self.run_child(ALLOCATE.format(200) + "raise SystemExit(7)", TEST_MEMORY_LIMIT_MB="100")
        self.assertEqual(code, 7)
        self.assertIn("limit 100 MiB", errors)

    def test_forwards_a_signal_and_reports_the_death(self):
        caught = self.start("import signal\nsignal.signal(signal.SIGTERM, lambda *_: exit(9))\n"
                            "print('ready', flush=True)\nwhile True: signal.pause()")
        self.assertEqual(caught.stdout.readline(), "ready\n")
        caught.send_signal(signal.SIGTERM)
        caught.communicate(timeout=60)
        self.assertEqual(caught.returncode, 9)
        self.assertEqual(self.run_child("import os; os.kill(os.getpid(), 9)")[0], 128 + 9)

    def test_appends_the_peak_to_the_log(self):
        with tempfile.TemporaryDirectory() as directory:
            log = Path(directory) / "peaks"
            for size in (100, 200):
                self.run_child(ALLOCATE.format(size), TEST_MEMORY_LOG=str(log))
            rows = [line.split("\t") for line in log.read_text().splitlines()]
        self.assertEqual([row[0] for row in rows], ["reference/roles"] * 2)
        self.assertEqual([int(row[1]) // 100 for row in rows], [1, 2])


if __name__ == "__main__":
    unittest.main()
