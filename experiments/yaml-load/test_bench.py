import sys
import unittest

from bench import invoke, summarize
from workloads import MIB, SHAPES, SIZES, generate


class BenchTests(unittest.TestCase):
    def test_matrix(self):
        digests = set()
        for shape in SHAPES:
            for size in SIZES:
                data, digest, count = generate(shape, size)
                self.assertEqual(len(data), size * MIB)
                self.assertGreater(count, 0)
                self.assertNotIn(digest, digests)
                digests.add(digest)
                if size == 1:
                    self.assertEqual(generate(shape, size), (data, digest, count))
                self.assertLess(len(data.splitlines()[-1]), 4096)

    def test_quartiles_use_rates(self):
        result = {
            "version": "v1",
            "sha256": "abc",
            "samples_ns": [10**9, 2 * 10**9, 4 * 10**9],
        }
        summary = summarize(result, "abc", 3, 4 * MIB)
        self.assertEqual(summary["median_mib_s"], 2)
        self.assertEqual(summary["iqr_mib_s"], 1.5)

    def test_no_measurement_on_invalid_response(self):
        result = {"version": "v1", "sha256": "abc", "samples_ns": [1, 2, 3]}
        for change in (
            {"sha256": "wrong"},
            {"version": ""},
            {"samples_ns": []},
            {"samples_ns": [0, 2, 3]},
            {"samples_ns": [1, True, 3]},
            {"samples_ns": [1, 2, 3, 4]},
        ):
            with self.subTest(change=change), self.assertRaises(ValueError):
                summarize(result | change, "abc", 3, MIB)

    def test_child_failures(self):
        for code, exc in (
            ("raise SystemExit(3)", ValueError),
            ("print('x'*70000)", ValueError),
            ("print('invalid')", ValueError),
            ("import time;time.sleep(3)", TimeoutError),
        ):
            with self.subTest(code=code), self.assertRaises(exc):
                invoke(
                    [sys.executable, "-c", code],
                    b"input",
                    0.3 if exc is TimeoutError else 5,
                )


if __name__ == "__main__":
    unittest.main()
