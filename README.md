# Docpresser

Qualification and synthetic-workload harness for structured documents. YAML and
JSON (I-JSON/JCS) today; XML, XHTML, SVG, OOXML and PDF planned.

**Experimental release v0.3.0**

Docpresser generates deterministic workloads or binds a pack from
`structcorpus`. It runs subject drivers in separate processes, records
NDJSON evidence and independently verifies results against the pack.
Releases are source-only signed tags. Commands, schemas and evidence
formats may change before 1.0.

**Upgrading from v0.2.x.** Keep v0.2.5 available to verify existing v0.2.x
evidence. Version 0.3.0 requires versioned artifact contracts and rejects
legacy packs and run manifests. Generate or bind a new pack and rerun the
subjects to produce evidence for v0.3.0.

Run manifests written by 0.1.0 record a fixed placeholder in
`subjects[].version`; it does not identify the subject's version. Later
versions record the version each driver reports in its handshake.

Docpresser generates or binds deterministic workload packs (including pinned
[`3leaps/structcorpus`](https://github.com/3leaps/structcorpus) releases), drives
document readers, emitters, canonicalizers, and extractors inside bounded
out-of-process execution environments, and independently verifies retained
evidence against the selected input pack.

Results separate four distinct axes and never collapse them into a single
composite score:

- **Correctness:** outcome against the pack's format or profile expectations
  (`pass`, `fail`, `unsupported`, `inconclusive`).
- **Adversarial containment:** bounded structured refusal versus process crash,
  stack exhaustion, timeout, or out-of-memory termination under hostile inputs.
- **Migration divergence:** structured behavioral differences between dialects or
  engines (for example YAML 1.2.2 Core Schema versus legacy YAML 1.1 scalars and
  merge keys), reported without treating an incumbent engine as the format oracle.
- **Telemetry:** throughput, latency percentiles, peak physical RSS, and memory
  amplification ratios tied to recorded binary, toolchain, and host facts.

## Compare YAML loaders

[Run the YAML load comparison](experiments/yaml-load/README.md) to measure
eight engines on deployment lists, nested API descriptions and wide
configuration maps. The standalone experiment checks loaded values and
reports throughput, variation and peak child memory. Use the separate
containment workflow for malformed or hostile inputs.

## Documentation

- [Architecture](docs/architecture.md)
- [First-wave build packet](docs/development/wave-one.md)

## Contributing

Read [AGENTS.md](AGENTS.md) alongside the canonical
[3leaps Crucible role catalog](https://github.com/3leaps/crucible/tree/24c8920dfafdd8a977c8873597562e4ed20e3204/config/agentic/roles)
and
[fierce-collaboration review standard](https://github.com/3leaps/crucible/blob/24c8920dfafdd8a977c8873597562e4ed20e3204/docs/standards/fierce-collaboration-review.md).

## License

Licensed under either of `Apache-2.0` or `MIT` at your option.
