# Docpresser Subject Drivers (`docpresser-driver/v0`)

Each directory under `drivers/` is an **independent, standalone subject driver** (with its own `go.mod`, `Cargo.toml`, `package.json`, or runtime script). The `docpresser` coordinator binary (`CGO_ENABLED=0`) never parses a test document itself and never runs a target or baseline parser in-process; `docpresser run` invokes subject drivers out-of-process under `internal/containment`. (Foundation libraries it builds on link `gopkg.in/yaml.v3` for their own metadata; it is never used on test documents.)

## Driver Inventory (Wave 1)

| Directory                  | Subject ID                                                                             | Role     | Language / Engine                                                                                           | Build / Command                                                          |
| :------------------------- | :------------------------------------------------------------------------------------- | :------- | :---------------------------------------------------------------------------------------------------------- | :----------------------------------------------------------------------- |
| `drivers/yamlprims-go/`    | `yamlprims-go`                                                                         | Target   | Go (`3leaps/yamlprims` + `3leaps/canonprims`)                                                               | `cd drivers/yamlprims-go && go build -o ../../bin/driver-yamlprims-go .` |
| `drivers/yamlprims-rust/`  | `yamlprims-rust`                                                                       | Target   | Rust (`yamlprims` crate)                                                                                    | `cd drivers/yamlprims-rust && cargo build --release --locked`            |
| `drivers/serde-yaml-rust/` | `serde-yaml-rust`                                                                      | Baseline | Rust (`serde_yaml` 0.9.34+deprecated over `unsafe-libyaml`, untyped `Value` load path)                      | `cd drivers/serde-yaml-rust && cargo build --release --locked`           |
| `drivers/go-yamlv3/`       | `go-yamlv3`                                                                            | Baseline | Go (`gopkg.in/yaml.v3`)                                                                                     | `cd drivers/go-yamlv3 && go build -o ../../bin/driver-go-yamlv3 .`       |
| `drivers/python-yaml/`     | `python-pyyaml-safe` / `python-pyyaml-csafe` / `python-builtin-yaml11`                 | Baseline | Python 3 (`PyYAML SafeLoader`, `CSafeLoader`, built-in YAML 1.1 parser)                                     | `python3 drivers/python-yaml/driver.py --engine pyyaml-safe`             |
| `drivers/node-yaml/`       | `node-yaml`                                                                            | Baseline | Node.js (`js-yaml`, required / native JCS)                                                                  | `node drivers/node-yaml/driver.mjs`                                      |
| `drivers/js-host/`         | `baseline-jcs`, `canonprims-ts`, `yamlprims-ts` (bundled); others by adapter directory | Baseline | JavaScript ES-module subject under `node`, `deno`, `bun`, a CSP browser page or a workerd isolate (`--env`) | `node drivers/js-host/driver.mjs --subject baseline-jcs --env node`      |

The eight YAML load subjects also support a standalone [repeat-load benchmark](../experiments/yaml-load/README.md) on generated inputs.

## Wire Protocol (`docpresser-driver/v0`)

1. **Handshake (`--docpresser-handshake`):**
   - Invoked once per subject at the start of `docpresser run`, with the flag appended after the driver's own arguments. The driver prints one JSON object (`version`, `subject`, `subject_version`, `language`, `engine`, `formats`, `operations`), which is recorded in `run-manifest.json`. `subject_version` must name the parser that actually runs; a driver whose requested engine is unavailable exits non-zero, and the run fails before any evidence is written.
2. **Per-case Execution (`stdin` -> `stdout`):**
   - `docpresser` writes a single JSON `CaseRequest` to `stdin` (with `input_base64`, `format`, `operation`, `profile`, and optional `budgets`).
   - The driver writes a single JSON `CaseResponse` to `stdout` (`status` in `ok | rejected | refused_bounded | unsupported | crash`, plus `canonical_value`, `output_sha256`, `output_bytes`, and structured `error` when rejected/refused).
