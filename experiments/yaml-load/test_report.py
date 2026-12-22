"""Controls for complete-looking runs that must not produce a report."""

import unittest
from contextlib import redirect_stdout
from io import StringIO
from unittest.mock import patch

from bench import ENGINES, sha, summarize
from report import render, verify
from workloads import MIB, SHAPES, SIZES


class ReportTests(unittest.TestCase):
    def setUp(self):
        # Isolate report validation from workload generation.
        def fixture(shape, size):
            return bytes(size * MIB), "f" * 64, 1

        self.enterContext(patch("report.generate", fixture))
        self.manifest = dict(
            kind="manifest",
            engines=list(ENGINES),
            shapes=list(SHAPES),
            sizes_mib=list(SIZES),
            iterations=3,
            warmups=1,
            timeout_seconds=180,
        )
        self.trials = []
        for shape in SHAPES:
            for size in SIZES:
                data, digest, count = fixture(shape, size)
                observed = dict(version="v1", sha256=digest, samples_ns=[10**9] * 3)
                result = summarize(observed, digest, 3, len(data))
                record = dict(
                    result,
                    kind="trial",
                    status="ok",
                    shape=shape,
                    input_bytes=len(data),
                    records=count,
                    input_sha256=sha(data),
                    expected_sha256=digest,
                    driver_sha256="a" * 64,
                    child_peak_rss_bytes=100,
                )
                self.trials.extend(dict(record, engine=e) for e in ENGINES)
        self.rows = [
            self.manifest,
            *self.trials,
            dict(kind="summary", trials=72, failed=0),
        ]

    def test_valid(self):
        self.assertEqual(len(verify(self.rows)[2]), 72)

    def test_short_samples_even_when_manifest_agrees(self):
        self.manifest["iterations"] = 2
        for row in self.trials:
            row["samples_ns"] = [10**9] * 2
        with self.assertRaisesRegex(ValueError, "manifest"):
            verify(self.rows)

    def test_invalid_manifest_limits(self):
        for key, value in [
            ("iterations", 101),
            ("iterations", 3.0),
            ("warmups", -1),
            ("warmups", 11),
            ("warmups", False),
            ("timeout_seconds", 0),
        ]:
            with (
                self.subTest(key=key, value=value),
                patch.dict(self.manifest, {key: value}),
                self.assertRaisesRegex(ValueError, "manifest"),
            ):
                verify(self.rows)

    def test_invalid_identity(self):
        for key, value in [
            ("version", "  "),
            ("version", 1),
            ("driver_sha256", ""),
            ("driver_sha256", "g" * 64),
            ("driver_sha256", "a" * 63),
            ("driver_sha256", None),
        ]:
            with (
                self.subTest(key=key, value=value),
                patch.dict(self.trials[0], {key: value}),
                self.assertRaisesRegex(ValueError, "identity"),
            ):
                verify(self.rows)

    def test_missing_identity(self):
        for key in ("driver_sha256", "version"):
            with (
                self.subTest(key=key),
                patch.dict(self.trials[0]),
                self.assertRaisesRegex(ValueError, "identity"),
            ):
                del self.trials[0][key]
                verify(self.rows)

    def test_reproduction_and_dispersion(self):
        self.manifest.update(
            host="test",
            logical_cpus=1,
            commit="0" * 40,
            dirty=False,
            tools={"go": "go"},
        )
        manifest, versions, trials = verify(self.rows)
        trials[0].update(median_mib_s=10, iqr_mib_s=2)
        trials[1].update(median_mib_s=10, iqr_mib_s=2.1)
        output = StringIO()
        with redirect_stdout(output):
            render(manifest, versions, trials)
        text = output.getvalue()
        self.assertIn(
            '"$work/py/bin/python" bench.py --python "$work/py/bin/python"', text
        )
        self.assertIn('"$work/py/bin/python" report.py', text)
        self.assertIn("--warmups 1 --iterations 3 --timeout 180", text)
        self.assertIn("sibling keys in one flat configuration mapping", text)
        self.assertEqual(text.count("1 MiB (1), 4 MiB (1), 8 MiB (1)"), 3)
        self.assertEqual(text.count("| High |"), 1)
