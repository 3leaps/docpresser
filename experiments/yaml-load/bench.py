"""Run the isolated YAML load comparison on trusted generated inputs."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import shutil
import signal
from statistics import median, quantiles
import subprocess
import sys
import tempfile
import time

from workloads import generate, SHAPES, SIZES, MIB

ROOT = Path(__file__).resolve().parents[2]
DRIVERS = ROOT / "drivers"
ENGINES = (
    "yamlprims-go",
    "go-yamlv3",
    "yamlprims-rust",
    "serde-yaml-rust",
    "python-pyyaml-csafe",
    "node-yaml",
    "yamlprims-ts",
    "python-pyyaml-safe",
)


def commands(python):
    result = {}
    for name in ENGINES:
        if name.startswith("python-"):
            result[name] = [
                python,
                str(DRIVERS / "python-yaml/driver.py"),
                "--engine",
                name.removeprefix("python-"),
            ]
        elif name in ("node-yaml", "yamlprims-ts"):
            result[name] = ["node", str(DRIVERS / "node-yaml/driver.mjs")]
            if name == "yamlprims-ts":
                result[name].extend(["--engine", name])
        elif name.endswith("-rust"):
            result[name] = [str(DRIVERS / name / "target/release" / name)]
        else:
            result[name] = [str(ROOT / "bin" / ("driver-" + name))]
    return result


def capture(*cmd):
    return subprocess.check_output(cmd, cwd=ROOT, text=True, timeout=20).strip()


def sha(data):
    return hashlib.sha256(data).hexdigest()


def metadata(python):
    return {
        "host": platform.platform(),
        "arch": platform.machine(),
        "logical_cpus": os.cpu_count(),
        "cpu": platform.processor() or platform.machine(),
        "commit": capture("git", "rev-parse", "HEAD"),
        "tools": {
            cmd[0].split("/")[-1]: capture(*cmd)
            for cmd in (
                ("go", "version"),
                ("rustc", "--version"),
                (python, "--version"),
                ("node", "--version"),
            )
        },
        "dirty": bool(capture("git", "status", "--porcelain")),
        "source_sha256": {
            str(p.relative_to(ROOT)): sha(p.read_bytes())
            for p in (
                Path(__file__).resolve(),
                Path(__file__).with_name("workloads.py").resolve(),
            )
        },
    }


def invoke(command, data, timeout):
    # One process per engine and workload. wait4 attributes RSS to this specific child.
    with (
        tempfile.TemporaryDirectory() as tmp,
        tempfile.TemporaryFile() as src,
        tempfile.TemporaryFile() as out,
        tempfile.TemporaryFile() as err,
    ):
        src.write(data)
        src.seek(0)
        proc = subprocess.Popen(
            command,
            stdin=src,
            stdout=out,
            stderr=err,
            cwd=tmp,
            env={
                "PATH": os.environ["PATH"],
                "HOME": tmp,
                "TMPDIR": tmp,
                "LANG": "C",
                "PYTHONUTF8": "1",
            },
            start_new_session=True,
        )
        deadline = time.monotonic() + timeout
        try:
            while True:
                pid, status, usage = os.wait4(proc.pid, os.WNOHANG)
                if pid:
                    proc.returncode = os.waitstatus_to_exitcode(status)
                    break
                if time.monotonic() >= deadline:
                    raise TimeoutError("driver deadline exceeded")
                if any(os.fstat(f.fileno()).st_size > 65536 for f in (out, err)):
                    raise ValueError("driver output exceeded 64 KiB")
                time.sleep(0.02)
        finally:
            if proc.returncode is None:
                try:
                    os.killpg(proc.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                proc.wait()
        if proc.returncode:
            err.seek(0)
            raise ValueError(
                f"exit {proc.returncode}: {err.read(500).decode(errors='replace')}"
            )
        if any(os.fstat(f.fileno()).st_size > 65536 for f in (out, err)):
            raise ValueError("driver output exceeded 64 KiB")
        out.seek(0)
        return json.load(out), usage.ru_maxrss * (
            1 if sys.platform == "darwin" else 1024
        )


def summarize(result, expected, iterations, size):
    if not isinstance(result, dict) or result.get("sha256") != expected:
        raise ValueError("semantic digest mismatch")
    samples = result.get("samples_ns")
    if (
        not isinstance(samples, list)
        or len(samples) != iterations
        or any(type(t) is not int or t <= 0 for t in samples)
    ):
        raise ValueError("invalid sample count or duration")
    if not isinstance(result.get("version"), str) or not result["version"].strip():
        raise ValueError("missing parser version")
    rates = [size / MIB * 1e9 / t for t in samples]
    q1, _, q3 = quantiles(rates, n=4, method="inclusive")
    return {
        "version": result["version"],
        "observed_sha256": result["sha256"],
        "samples_ns": samples,
        "median_mib_s": median(rates),
        "q1_mib_s": q1,
        "q3_mib_s": q3,
        "iqr_mib_s": q3 - q1,
    }


def valid_counts(warmups, iterations, timeout):
    return (
        type(warmups) is int
        and 0 <= warmups <= 10
        and type(iterations) is int
        and 3 <= iterations <= 100
        and type(timeout) is int
        and timeout > 0
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--python", default=sys.executable)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--warmups", default=1, type=int)
    parser.add_argument("--iterations", default=5, type=int)
    parser.add_argument("--timeout", default=180, type=int)
    parser.add_argument("--engines", nargs="+", choices=ENGINES, default=ENGINES)
    parser.add_argument("--shapes", nargs="+", choices=SHAPES, default=SHAPES)
    parser.add_argument("--sizes", nargs="+", type=int, choices=SIZES, default=SIZES)
    a = parser.parse_args()
    if sys.platform not in ("linux", "darwin") or not valid_counts(
        a.warmups, a.iterations, a.timeout
    ):
        parser.error(
            "requires Linux or macOS, 0..10 warmups, 3..100 iterations and positive timeout"
        )
    if any(len(set(v)) != len(v) for v in (a.shapes, a.sizes, a.engines)):
        parser.error("duplicate matrix entries")
    cmds = commands(a.python)
    failed = 0
    meta = metadata(a.python)
    with a.out.open("x") as f:

        def write(row):
            print(json.dumps(row, sort_keys=True), file=f, flush=True)

        write(
            dict(
                meta,
                engines=a.engines,
                shapes=a.shapes,
                sizes_mib=a.sizes,
                warmups=a.warmups,
                iterations=a.iterations,
                timeout_seconds=a.timeout,
                kind="manifest",
            )
        )
        for shape in a.shapes:
            for size in a.sizes:
                data, expected, count = generate(shape, size)
                for engine in a.engines:
                    row = dict(
                        kind="trial",
                        engine=engine,
                        shape=shape,
                        input_bytes=len(data),
                        records=count,
                        input_sha256=sha(data),
                        expected_sha256=expected,
                    )
                    try:
                        cmd = cmds[engine].copy()
                        exe = shutil.which(cmd[0])
                        if not exe:
                            raise FileNotFoundError(cmd[0])
                        cmd[0] = os.path.abspath(exe)
                        subject = Path(
                            cmd[1]
                            if engine.startswith("python-")
                            or engine in ("node-yaml", "yamlprims-ts")
                            else cmd[0]
                        )
                        row["driver_sha256"] = sha(subject.read_bytes())
                        result, rss = invoke(
                            cmd + ["--bench-load", str(a.warmups), str(a.iterations)],
                            data,
                            a.timeout,
                        )
                        if rss <= 0:
                            raise ValueError("missing RSS")
                        row.update(
                            summarize(result, expected, a.iterations, len(data)),
                            child_peak_rss_bytes=rss,
                            status="ok",
                        )
                    except (OSError, ValueError) as exc:
                        row.update(status="failed", error=str(exc))
                        failed += 1
                    write(row)
                    print(
                        shape,
                        size,
                        engine,
                        row.get("median_mib_s", row.get("error")),
                        flush=True,
                    )
        write(
            dict(
                kind="summary",
                failed=failed,
                trials=len(a.shapes) * len(a.sizes) * len(a.engines),
            )
        )
    return int(failed > 0)


if __name__ == "__main__":
    sys.exit(main())
