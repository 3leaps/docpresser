# Changelog

## [Unreleased]

## [0.3.0] - 2026-12-22

- **Breaking change.** Use v0.2.5 to verify existing v0.2.x evidence. For v0.3.0, generate or bind a new pack and rerun the subjects.
- The YAML drivers support repeated in-process loads of generated workloads. The standalone comparison records per-load durations, verified value digests, throughput quartiles and peak child RSS. Go, Rust and native TypeScript use yamlprims 0.5.0.
- `docpresser version` and `envinfo` print the version that run evidence records: the link-time version when set, otherwise the module version Go recorded for the binary. A binary built by `go install github.com/3leaps/docpresser/cmd/docpresser@v0.3.0` now reports that version instead of `dev`.
- Artifacts record contract identities. `pack.json`, `run-manifest.json` and verification reports carry `contract: {id, sha256}` in place of `version` and `schema_sha256`; ids include a component and revision, such as `docpresser.pack/1`, and the digest covers the contract's schema assets and, for `pack` and `comparator`, the normative semantic vectors that pin the case reading and comparison rules encoded in Go. A pack also records the comparator contract its expectations target. A run manifest binds the pack by digest and contract, binds the observations by digest, count and contract, and records the driver protocol for the run and for each subject. A report records each input's digest and contract as read, the comparator contract and the verifier build; a digest or contract is omitted when the input could not be read. Observation records no longer carry a version.
- Readers resolve each artifact's contract in a fixed registry and refuse an unknown contract, a digest that differs from the registry's, or a contract of another component. Artifacts written before contract identities are refused as `contract_legacy_v0`, naming the release that verifies them (v0.2.5 for the v0.2.x schemas).
- Artifacts are decoded strictly: invalid UTF-8, escaped unpaired surrogates, a repeated member name at any depth, data after the value, a member name that matches a field only when case is ignored, `null` for a field that cannot hold it, and a non-zero number that a float field would hold as zero are refused. Case records in `cases.ndjson` are validated against a schema for the first time.
- Case `input_path` values must not contain a backslash, on every platform.
- Verification is stricter about what it credits. A run whose every answer is `unsupported` is `inconclusive`, not `pass`. The containment verdict is `refused_bounded` only when a refusal was observed; budgets checked without a breach give `within_budget`, and containment in scope with nothing observed gives `inconclusive`. Malformed driver output is counted as `protocol_error` instead of `crash_signal`, with its own counter. An observation whose operation differs from its case's is an `operation_mismatch` finding. An expected error phase must be reported: an observation with no phase no longer satisfies it.
- Observations record `peak_rss_bytes: null` when the platform does not report peak RSS, instead of `0`, and always record `output_bytes`: the size the driver reported, else the length of the canonical value it returned, `0` for an answer without output, and `null` for an accepted answer that established neither. A reported size smaller than the returned canonical value is a `protocol_error` (`output_bytes_below_value`), and verification takes a retained canonical value's length as a lower bound on the output size when `output_bytes` is `null` or smaller. A lower bound can establish an output or amplification breach but never compliance. A budget is never credited as met without a measurement: an RSS, output or amplification budget whose measurement is `null`, or is only a lower bound within the budget, is counted as `budget_unmeasured`, and the containment verdict is then `inconclusive` unless a more severe outcome was observed. Report telemetry records `peak_rss_bytes` and `max_amplification_ratio` as `null` when no observation measured them, computes `max_amplification_ratio` from exact output sizes only, and reports ratios established only by a lower bound separately as `max_amplification_ratio_lower_bound`, rounded down.
- `run` checks each case input's length and SHA-256 immediately before sending it to a subject, and stops if the bytes differ from the validated pack.
- `pack` loading and `verify` evaluate the `cases.ndjson` bytes whose digest they checked, read once, instead of reading the file a second time to parse it.
- Case records are checked more closely: `budgets` must set at least one budget, `expected.error_phase` must be one of the phases observations report, and a `migration_divergence` case must expect `accept`.
- The coordinator digest recorded in run manifests and reports is read once per process: on Linux it is the SHA-256 of the executing image; on other platforms it is the SHA-256 of the file at the executable's path when first read, and a replacement or modification of that file is not detected. `run` and `verify` fail if the executable cannot be read, instead of recording a substitute digest. The digest is self-reported and is not an attestation.
- `run` refuses an output directory that already holds `run-manifest.json` or `observations.ndjson`.

## [0.2.5] - 2026-12-03

- New `js-host` driver runs a JavaScript ES-module subject under a selected environment: `node`, `deno`, `bun`, a page in a pinned `chrome-headless-shell` served with a strict Content-Security-Policy (`browser-strict-csp`) or one that also allows WebAssembly compilation (`browser-csp-wasm`), or a worker in a pinned workerd (`edge-isolate`). Every host runs under a supervisor that leads its own process group and kills that group when the host exits or the driver goes away. The handshake runs environment controls, each of which must give its expected result for the expected reason, and any failed control refuses the handshake. The facts line records the runtime facts the driver observes and the subject's load outcome; a subject that fails to load, or that the browser refuses by policy, answers every case `unsupported`. Variable stderr text is hex-encoded. A subject can run a digest-pinned package archive, read without `tar`. Bundled subjects are `baseline-jcs`, `canonprims-ts` and `yamlprims-ts`; the package archives are not in the repository. The driver runs on macOS and Linux and refuses to start on Windows. `make driver-js-host` runs its tests.
- docpresser hashes a driver's command and file arguments in chunks when it records the driver digest, instead of reading each file whole. On Linux a driver's recorded peak memory includes docpresser's own peak, so reading a large driver binary such as Node (over 100 MB) could make later drivers in the same process appear to exceed their memory limit and be recorded as out-of-memory kills. The digest is unchanged.
- `bind-corpus` binds only YAML records from a structcorpus checkout. Records of another format, such as the JSON records a newer corpus holds in its case index and hydrated manifest, are skipped instead of failing the bind. A YAML record whose `schema_version` is not `case/v1`, or a record with no `format`, fails the bind.
- The release tag is an explicit input: every release `make` target that takes a release tag requires `DOCPRESSER_RELEASE_TAG` and no longer defaults it from `VERSION`. Those targets refuse a generic `RELEASE_TAG`, even an empty one, from the environment or the `make` command line before any other step runs.
- `scripts/release-guard-tag-version.sh` checks the release tag input before it runs any git command, so a generic `RELEASE_TAG` is refused even outside a repository.
- `make release-prepare-tag-message` drafts a new tag message from the release's dated `CHANGELOG.md` section, copied as written after the changelog passes its release guard. The draft carries a review-marker line that tagging refuses until it is deleted.
- A `Verify release tag` workflow re-checks each pushed version tag. It binds to the tag object named by the push event, installs Decernor from a digest pinned in `config/release/decernor-ci-sha256.txt`, verifies the tag against the pin in its tagged commit, and requires GitHub to report the tag verified. It refuses a generic `RELEASE_TAG`.
- The unused `package`, `package-sign`, `release-verify-keys` and `verify-release-key` targets and their packaging and key-export scripts are removed. Releases remain source-only signed tags.
- The public-surface scan builds its baseline configuration in a temporary directory at run time; no scan configuration is kept in the repository. A root `.yamllint` sets two-space indentation, matching the formatter.

## [0.2.4] - 2026-11-22

- New `serde-yaml-rust` baseline driver loads YAML through `serde_yaml` 0.9.34+deprecated's public untyped API: `from_slice` into `serde_yaml::Value` with no profile and for `yamlprims-core-merge-as-key`, the `Deserializer::from_slice` document iterator for `yaml-core`, and `apply_merge` for `yamlprims-core-merge-apply`. It reports the same value notation as the `yamlprims-rust` driver. Its handshake reports the `serde_yaml` and `unsafe-libyaml` versions resolved by its committed `Cargo.lock`, and its build fails unless the lock matches the exact `serde_yaml` pin. `serde_yaml` keeps merge keys as ordinary keys and exposes no resource limits, so every other profile, including unknown names and profiles that reject merge keys or set limits, answers `unsupported` with `unsupported_profile`. Errors are classified from `serde_yaml`'s fixed diagnostics without matching input text quoted in a message.
- `bind-corpus` reads structcorpus case budgets under their actual field names (`wall_ms`, `memory_bytes`, `output_bytes`). Previously it read other names, so a declared budget bound as zero and displaced the containment defaults. A budget object that is null, empty, or has an unknown field or a value that is not a positive integer now fails the bind, and on the containment axis an undeclared budget takes the containment default. Binding the structcorpus `stress` tier still fails: its resource-ladder cases carry no value expectations.
- `bind-corpus` binds the corpus from a snapshot of the checked-out commit's tree, read with git plumbing with replacement objects disabled, and checks every blob against its object id; working-tree, ignored, index-hidden and replaced content cannot enter the pack. The corpus root must be the top of its own clean git checkout, git environment variables that redirect the repository are ignored, and symbolic links or submodules in the corpus tree are refused. Previously, when the commit could not be read it recorded a fixed default commit, and it read files from the working tree.
- `make driver-serde-yaml-rust` builds and tests the driver with `--locked`; CI builds and tests both Rust drivers on Linux and macOS with each driver's minimum Rust version, and the cross-driver unsupported-operation test covers the new driver.

## [0.2.3] - 2026-11-21

- The `go-yamlv3`, `yamlprims-go`, `python-yaml` and `node-yaml` drivers no longer report an `error_phase` for an unsupported operation. That phase failed observation schema validation and stopped the run. 0.2.2 fixed only the `yamlprims-rust` driver, and its note that the Go drivers already omitted the phase was incorrect.
- The `node-yaml` driver answers `unsupported` for operations other than `load_value` and `project_jcs` instead of loading the input.
- A test sends every subject driver an unsupported operation through the same client path as `docpresser run` and validates the resulting observation against the observation schema. The Linux CI job installs `js-yaml` 4.1.0 for the `node-yaml` driver and requires every driver toolchain for this test.

## [0.2.2] - 2026-11-20

- The `yamlprims-rust` driver no longer reports an `error_phase` for an unsupported operation, matching the Go drivers. Previously its `driver` phase failed observation schema validation and stopped the run. `make driver-yamlprims-rust` and CI now also run the driver's tests, which check its error phases against the observation schema.
- On Linux, a driver's recorded peak memory is never lower than the memory docpresser held when it started the driver; `SECURITY.md` and the architecture document now say so. The fault-driver test sets its memory ceiling from the test process's own memory, tests out-of-memory detection by measured memory and by stderr separately, and allows a loaded host more time to start drivers in the handshake test.

## [0.2.1] - 2026-11-20

- The `yamlprims-rust` driver's `Cargo.lock` is committed, and the driver builds with `--locked` (`make driver-yamlprims-rust`). CI builds it on Linux and macOS with the minimum Rust version declared in its `Cargo.toml`.

## [0.2.0] - 2026-11-18

- Breaking (user configuration): the optional user configuration file is now JSON, `~/.config/3leaps/docpresser.json`, holding one object whose only key is `run_root` (a string). An existing `docpresser.yaml` is reported as an error instead of being read, and `DOCPRESSER_CONFIG_PATH` files must be JSON. docpresser no longer uses a YAML parser of its own.
- Breaking (run-manifest.json): `docpresser run` now calls each driver with `--docpresser-handshake` before any case and records what it reports. Each `subjects[]` entry carries `driver_subject` (the subject name the driver reports), `subject_version`, `language`, `engine`, `formats`, and `operations`; the `version` field is removed. The manifest also records `docpresser_version`, the docpresser build that wrote it. A failed or invalid handshake stops the run before any evidence is written. In manifests written by 0.1.0, `subjects[].version` is a fixed placeholder and does not identify the subject's version.
- A case response whose `subject_version` differs from the handshake is recorded as `protocol_error` with `subject_version_mismatch`.
- The Python driver runs only the engine requested and fails when it is unavailable: `pyyaml-safe` requires PyYAML, `pyyaml-csafe` requires PyYAML built with libyaml, and the built-in YAML 1.1 parser is selected explicitly with `--engine builtin-yaml11`. The undocumented `yamlprims` engine is removed.
- The Go drivers report the module versions recorded in their build information, the Node driver reports both js-yaml and Node versions and fails its handshake when js-yaml is not installed, and the Rust driver pins `yamlprims` exactly.
- The `yamlprims-go` and `yamlprims-rust` drivers use yamlprims v0.3.0; the Rust driver reports its exact yamlprims pin, and its build fails unless Cargo.lock resolves that same version.
- `make check` is the non-mutating CI gate; `make pr-final` adds a required public-surface scan of the tree, commits, pull-request text and branch name; `make prepush` and the pre-push hook run that scan when a catalog is configured.
- CI scans pull requests, including forks, with the scanner's built-in baseline.
- Containment scratch directories are named `docpresser-run-*`.
- Add `SECURITY.md`, and describe driver containment as implemented: wall-clock timeout, temporary working directory, scrubbed environment and capped output, with process-group termination and peak-memory measurement on Unix. Enforced memory ceilings, filesystem and network isolation, and container execution remain target design.

## [0.1.0] - 2026-11-17

- Add the Docpresser CLI foundation, embedded application identity, and runtime diagnostics.
- Add pack schemas, `structcorpus` pin hydration, deterministic synthetic workload generation, and pack validation.
- Add out-of-process containment supervision, line-delimited JSON driver execution, and schema-validated NDJSON evidence recording.
- Add the independent four-axis verifier (`correctness`, `containment`, `migration_divergence`, `telemetry`), summary reporting, and Wave 1 YAML/JSON subject drivers.

[Unreleased]: https://github.com/3leaps/docpresser/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/3leaps/docpresser/compare/v0.2.5...v0.3.0
[0.2.5]: https://github.com/3leaps/docpresser/compare/v0.2.4...v0.2.5
[0.2.4]: https://github.com/3leaps/docpresser/compare/v0.2.3...v0.2.4
[0.2.3]: https://github.com/3leaps/docpresser/compare/v0.2.2...v0.2.3
[0.2.2]: https://github.com/3leaps/docpresser/compare/v0.2.1...v0.2.2
[0.2.1]: https://github.com/3leaps/docpresser/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/3leaps/docpresser/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/3leaps/docpresser/releases/tag/v0.1.0
