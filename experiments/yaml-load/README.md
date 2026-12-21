# YAML load comparison

Run the eight subject engines serially on macOS or Linux. This experiment
uses **only its own deterministic, single-document fixtures**. Keep hostile
inputs on the normal Docpresser containment path. The experiment is separate
from the v0 case protocol and does not produce a verified campaign pack.

## Reproduce

Start at the Docpresser root with Go, Rust, Node.js and Python 3.12 available.
Build both native pairs in release configuration. Use a Python wheel with
libyaml support and check both PyYAML loaders before starting.

```sh
mkdir -p bin
for name in yamlprims-go go-yamlv3; do
    (cd "drivers/$name" && go build -o "../../bin/driver-$name" .) || exit 1
done
for name in yamlprims-rust serde-yaml-rust; do
    (cd "drivers/$name" && cargo build --locked --release) || exit 1
done
work=$(mktemp -d)
python3.12 -m venv "$work/py"
"$work/py/bin/python" -m pip install --only-binary=:all: PyYAML==6.0.3
"$work/py/bin/python" -c 'from yaml import SafeLoader, CSafeLoader'
(cd drivers/node-yaml && npm ci --ignore-scripts --include=optional)
cd experiments/yaml-load
"$work/py/bin/python" -m unittest -q
"$work/py/bin/python" check_drivers.py --python "$work/py/bin/python"
"$work/py/bin/python" bench.py --python "$work/py/bin/python" --out "$work/load.ndjson" --warmups 3 --iterations 21 --timeout 900
"$work/py/bin/python" report.py "$work/load.ndjson" > "$work/load.md"
```

The full example uses three warmups and 21 measured loads. Rows with IQR
above 20% of median throughput remain visible and are excluded from speed
claims, including comparisons that use either flagged row.

The runner opens the output exclusively. Preserve both files. A smoke run
can use `--sizes 1 --shapes k8s --iterations 3` with a fresh output path.
The report command requires the full default matrix. It checks the regenerated
workload identifiers, completeness, stable subject identities and statistics.
The report also checks each recorded digest against the generated value.

The Go, Rust and native TypeScript yamlprims engines use 0.5.0. The Node
driver selects the native TypeScript engine with `--engine yamlprims-ts`
before `--bench-load`. The standard driver handshake still targets js-yaml.

## What is measured

Each child reads raw YAML once with `--bench-load WARMUPS ITERATIONS`.
The driver accepts 0–10 warmups and 1–100 measurements. The coordinator
requires at least three measurements for quartiles. The default is one
warmup and five recorded loads. Each load creates a fresh in-memory tree.
Startup, transport, hashing and result serialization are outside the timer.
Python and js-yaml decode UTF-8 once before timing. The byte-oriented
Go, Rust and native TypeScript APIs receive the original bytes. Go yaml.v3 separately checks
the document count before warmup. The yamlprims engines keep their default
resource limits and duplicate-key checks. Runtime garbage collection may
occur during a sample.

Each driver returns `samples_ns`, `sha256` and `version`. Every iteration,
including warmups, must agree on a SHA-256 of compact UTF-8 JSON with
sorted ASCII keys. The coordinator compares it to the generator's own
value tree. Fixtures use string keys, ASCII strings, booleans, small
integers, maps and lists. This restricted normalization is specific to
these workloads. A missing driver, process failure, timeout, malformed
output or digest mismatch fails the run.

- **k8s** uses a list of deployment maps with labels, rollout history,
  containers and probes.
- **openapi** uses nested paths, responses, schemas and block descriptions.
- **wide** uses a flat table of configuration keys and mixed scalar values.

One trailing comment fills the last partial record to reach exactly 1, 4
or 8 MiB. Each sample rate divides the full byte count in MiB by elapsed
seconds. The report gives the median and inclusive interquartile range
(Q3 minus Q1) of those rates. Peak RSS is the operating system's high-water
mark for the entire child, including runtime, input, warmups and verification.
It cannot isolate parser allocations. Compare results on the same host
and retain the raw sample durations, input hashes and driver identities.
