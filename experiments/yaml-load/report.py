"""Validate a complete eight-engine run and write Markdown tables to stdout."""

from itertools import product
import json
import re
from pathlib import Path
import sys

from statistics import median, quantiles

from bench import ENGINES, sha, valid_counts
from workloads import MIB, SHAPES, SIZES, generate


def verify(rows):
    manifest, *trials, footer = rows
    keys = set(product(SHAPES, SIZES, ENGINES))
    if manifest.get("kind") != "manifest" or any(
        manifest.get(k) != list(values)
        for k, values in (
            ("engines", ENGINES),
            ("shapes", SHAPES),
            ("sizes_mib", SIZES),
        )
    ):
        raise ValueError("expected a complete matrix in default order")
    if not valid_counts(
        manifest.get("warmups"),
        manifest.get("iterations"),
        manifest.get("timeout_seconds"),
    ):
        raise ValueError("invalid manifest counts or timeout")
    if footer != {"kind": "summary", "failed": 0, "trials": len(keys)}:
        raise ValueError("incomplete or failed run")
    if len(trials) != len(keys):
        raise ValueError("wrong number of trials")
    versions = {}
    fixtures = {}
    for row in trials:
        shape, size, engine = key = (
            row["shape"],
            row["input_bytes"] // MIB,
            row["engine"],
        )
        if key not in keys or row.get("status") != "ok" or row.get("kind") != "trial":
            raise ValueError(f"unexpected, repeated or failed trial {key}")
        keys.remove(key)
        if (shape, size) not in fixtures:
            data, expected, count = generate(shape, size)
            fixtures[shape, size] = (sha(data), expected, count, len(data))
        if fixtures[shape, size] != (
            row["input_sha256"],
            row["expected_sha256"],
            row["records"],
            row["input_bytes"],
        ):
            raise ValueError(f"workload mismatch {key}")
        version, driver = row.get("version"), row.get("driver_sha256")
        if (
            not isinstance(version, str)
            or not version.strip()
            or not isinstance(driver, str)
            or not re.fullmatch(r"[0-9a-f]{64}", driver)
        ):
            raise ValueError(f"invalid driver identity {key}")
        identity = (version, driver)
        if (
            versions.setdefault(engine, identity) != identity
            or type(row.get("child_peak_rss_bytes")) is not int
            or row["child_peak_rss_bytes"] <= 0
        ):
            raise ValueError(f"driver changed or missing child RSS {key}")
        if row["observed_sha256"] != row["expected_sha256"]:
            raise ValueError(f"wrong observed digest {key}")
        times = row["samples_ns"]
        if (
            not isinstance(times, list)
            or len(times) != manifest["iterations"]
            or any(type(t) is not int or t <= 0 for t in times)
        ):
            raise ValueError(f"invalid samples {key}")
        rates = [size * 1_000_000_000 / t for t in times]
        low, _, high = quantiles(rates, n=4, method="inclusive")
        stats = {
            "median_mib_s": median(rates),
            "q1_mib_s": low,
            "q3_mib_s": high,
            "iqr_mib_s": high - low,
        }
        if any(row[k] != v for k, v in stats.items()):
            raise ValueError(f"incorrect sample summary {key}")
    return manifest, versions, trials


def workload_line(shape, trials):
    counts = {
        r["input_bytes"] // MIB: r["records"] for r in trials if r["shape"] == shape
    }
    labels = {
        "k8s": "deployment maps in one list with labels, annotations and pod specs",
        "openapi": "paths in one mapping with nested schemas and block descriptions",
        "wide": "sibling keys in one flat configuration mapping",
    }
    sizes = ", ".join(f"{size} MiB ({counts[size]:,})" for size in SIZES)
    return f"Number of {labels[shape]} by size — {sizes}."


def main(path):
    manifest, versions, trials = verify(
        [json.loads(line) for line in Path(path).read_text().splitlines()]
    )
    render(manifest, versions, trials)


def render(manifest, versions, trials):
    print("# YAML load results\n")
    print(
        f"{manifest['host']}, {manifest['logical_cpus']} logical CPUs. "
        f"Each child ran {manifest['warmups']} warmup(s) followed by {manifest['iterations']} timed loads. "
        "Rates use the full input byte count. RSS covers the entire child, including verification.\n"
    )
    print(
        f"Docpresser base `{manifest['commit']}`, local changes present = {manifest['dirty']}.\n"
    )
    print(", ".join(manifest["tools"].values()) + "\n")
    for engine, (version, _) in versions.items():
        print(f"- {engine} — {version}")
    print("\n## Reproduce\n")
    print(
        "Use the build and environment steps in `experiments/yaml-load/README.md` at the commit above. "
        "Run from that directory with fresh output paths. Local changes, if present, are outside the recorded commit.\n"
    )
    print("```sh")
    print(
        '"$work/py/bin/python" bench.py --python "$work/py/bin/python" --out "$work/load.ndjson" '
        f"--warmups {manifest['warmups']} --iterations {manifest['iterations']} --timeout {manifest['timeout_seconds']}"
    )
    print('"$work/py/bin/python" report.py "$work/load.ndjson" > "$work/load.md"')
    print("```\n")
    print(
        "High dispersion means IQR exceeds 20% of the median rate. Keep these rows visible and exclude pairs containing them from speed claims.\n"
    )
    print(
        "Each input is one synthetic ASCII document with string keys and no anchors. The timed operation builds a value tree. "
        "The largest fixture reaches the default 8 MiB yamlprims input limit. "
        "PyYAML rows are context only. This run does not measure the yamlprims Python wheel."
    )
    for shape in SHAPES:
        print(f"\n## {shape}\n")
        print(workload_line(shape, trials) + "\n")
        print(
            "| MiB | Engine | Median MiB/s | IQR MiB/s | Child peak MiB | Dispersion |"
        )
        print("|---:|---|---:|---:|---:|---|")
        for r in trials:
            if r["shape"] == shape:
                flag = "High" if r["iqr_mib_s"] > 0.2 * r["median_mib_s"] else ""
                print(
                    f"| {r['input_bytes'] // MIB} | {r['engine']} | {r['median_mib_s']:.2f} | {r['iqr_mib_s']:.2f} | {r['child_peak_rss_bytes'] / MIB:.1f} | {flag} |"
                )


if __name__ == "__main__":
    main(sys.argv[1])
