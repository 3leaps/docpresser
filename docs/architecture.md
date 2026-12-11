# Architecture

Status: target design. Version 0.2.5 implements part of it: drivers run as
separate processes with a wall-clock timeout, a temporary working directory, a
scrubbed environment, and capped output; on Unix the process group is
terminated on timeout and peak memory is measured after exit (on Linux the
reading is never lower than the coordinator's own memory at driver start).
Network isolation, enforced memory ceilings, read-only working directories, and
container execution described below are target design, not yet implemented.
No benchmark result is claimed until verified execution evidence is recorded.

## Foundation and pins

Docpresser is a Go CLI (`github.com/3leaps/docpresser`) for generating or binding
deterministic structured-document workload packs, executing subject engines
inside bounded out-of-process containment, recording execution
evidence, and independently verifying that evidence against the selected input
pack.

Application identity (`.fulmen/app.yaml`): vendor `3leaps`, binary and
configuration name `docpresser`, environment prefix `DOCPRESSER_`, repository
category `cli`. `version --extended`, `envinfo`, and `doctor` expose runtime and
toolchain diagnostics on stderr.

Bootstrap baseline:

- CLI template: [`fulmenhq/forge-microtool-gimlet`](https://github.com/fulmenhq/forge-microtool-gimlet)
  at `v0.2.0` (`b0f95f9733805ceee5ea16d52b035021e3245531`), retaining MIT
  provenance notices while dual-licensing Docpresser contributions under
  `MIT OR Apache-2.0`.
- Go toolchain baseline: Go `1.26.11`+ (`GOTOOLCHAIN=local` in CI).
- Foundation library: `github.com/fulmenhq/gofulmen v0.3.6`
  (`8ecab1b6aa075a04fb3213059e71486fc87ca721`) for embedded identity, typed
  configuration, structured stderr logging, signal handling, catalog exit codes,
  offline JSON Schema validation, and bounded path discovery.
- Maintainer & CI runner image:
  `ghcr.io/fulmenhq/goneat-tools-runner-glibc:v0.5.18@sha256:4a57e05202758862f712c33f15648890660c991ce35e3404bff1c9820af70ac3`
  (`goneat v0.6.11`).
- Initial corpus pin (Wave 1): [`3leaps/structcorpus`](https://github.com/3leaps/structcorpus)
  commit `b52fcd090d6879a0bd58ec5a5496c6a4de90504e` (upgrading to a signed
  `structcorpus` release tag once published).

If the maintainer approves a newer foundation or runner pin during bootstrap,
record the exact version, commit/digest, and verification output in
`docs/development/foundation.md`.

## Package boundaries

```text
cmd/docpresser/                   CLI entry point
internal/cmd/                     commands and exit-code mapping
internal/config/                  typed runtime and campaign configuration
internal/pack/                    pack.json manifest, corpus-pin binding, validation
internal/generate/                deterministic seeded synthetic workload generators
internal/containment/             subprocess supervision (timeout, output caps), RSS & signal capture
internal/driver/                  line-delimited JSON / batch-manifest driver client
internal/evidence/                NDJSON evidence recorders and run inventories
internal/oracle/                  independent correctness, containment, and divergence verifier
internal/runner/                  profile admission, warm/cold trial scheduling, orchestration
internal/assets/                  embedded application identity
drivers/                          optional standalone subject-driver harnesses (built separately)
corpus/v1/                        tiny positive and negative evidence specimens (current contracts)
corpus/v0/                        specimens written before contract identities (refused as legacy)
schemas/docpresser/               contract registry and the schema assets of each contract revision
schemas/docpresser/contract/      contract identities, digests, registry and strict artifact decoding
schemas/docpresser/v0/            schemas of artifacts written before contract identities
profiles/                         named budget, containment, and workload profiles
pins/                             pinned upstream corpus commits/tags and SHA-256 inventories
```

Go import-graph tests enforce two strict boundaries:

1. `internal/oracle` never imports `internal/driver`, `internal/containment`,
   `internal/runner`, `internal/generate`, `internal/evidence` writers, or any
   document parser library.
2. No package in `github.com/3leaps/docpresser` exports a package named
   `structdoc` or links C parser libraries (`cgo` disabled by default for the
   coordinator binary: `CGO_ENABLED=0`).

## Input packs: corpus hydration and synthetic workloads

A pack directory contains `pack.json` plus content-addressed or indexed inputs
and expected-property declarations. `pack.json` is written only after all inputs
are finalized and records raw-byte SHA-256 digests, byte lengths, document
counts, format family (`yaml`, `json`, `xml`, `xhtml`, `svg`, `ooxml`, `pdf`),
and tier (`conformance`, `stress`, `migration`, `workload`).

Docpresser supports two pack sources:

1. **Pinned `structcorpus` hydration (`bind-corpus`):** invokes a pinned
   `3leaps/structcorpus` checkout (`python3 tools/corpus.py hydrate` + `verify`)
   into an isolated pack directory and binds the exact commit and hydrated file
   digests into `pack.json`. It reads a snapshot of the checked-out commit's
   tree (replacement objects disabled, each blob checked against its object
   id), never the working tree; the checkout must be the top of its own git
   work tree with no uncommitted or untracked changes. Each case's
   `execution.budgets` (`wall_ms`, `memory_bytes`, `output_bytes`, each a
   positive integer) binds exactly; on the containment axis an undeclared
   budget takes the containment default. Per-case profile revisions are not yet recorded in the pack, and
   cases without a value expectation (such as resource ladders) cannot be
   bound yet.
2. **Seeded synthetic scale packs (`generate`):** deterministically synthesizes
   large structured documents (`10 KiB` to `100 MiB` multi-document YAML
   streams, OpenAPI/schema trees, JSON/I-JSON payloads, deep XML/XHTML/SVG trees,
   and later OOXML/PDF containers) from a recorded `uint64` seed and generator
   version, together with independent invariant/digest expectations.

`verify` and `summarize` require both `--run <run-dir>` and `--pack <pack-dir>`
and verify that the pack digest and pack contract recorded in the run manifest
match the supplied pack. A run directory cannot supply its own input authority.

## Artifact contracts

Every artifact records the contract it is written under as `contract: {id,
sha256}`. An id has the form `docpresser.<component>/<revision>`; the digest is
the SHA-256 of a manifest listing the contract's schema assets. The supported
contracts are a fixed registry built into each release, and a reader refuses an
artifact whose contract is unknown, whose digest differs from the registry's,
or that belongs to another component.

| Component                                     | Records                                                                                                                                      |
| --------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| `pack` (`pack.json`, `cases.ndjson` records)  | its own contract and the `comparator` contract its expectations target                                                                       |
| `comparator`                                  | behavior only: the oracle's comparison rules                                                                                                 |
| `observation` (`observations.ndjson` records) | nothing; the run manifest binds their contract                                                                                               |
| `run-manifest`                                | its own contract; the pack's digest and contract; the observations' digest, count and contract; the driver protocol, overall and per subject |
| `verification-report`                         | its own contract; each input's digest and contract as read; the comparator contract; the verifier build                                      |

Each contract states which input contracts it may read. Artifacts are decoded
strictly: a repeated member name at any depth, invalid UTF-8, an escaped
unpaired surrogate, data after the value, or a member name that matches a
field only when case is ignored is refused. Artifacts written before contract
identities (`version: "docpresser/v0"`) are refused with the earlier release
that verifies them.

Behavior a contract revision encodes in Go rather than in its schemas, the
reading of case records for `pack` and the comparison rules for `comparator`,
is pinned by semantic vectors in `schemas/docpresser/semantics/`: inputs and
what each revision yields for them. Each such revision has a normative vector
set whose SHA-256 is a line of its contract manifest, under
`semantics/normative.json`, so the contract digest covers the normative
vectors as it covers schema assets: changing them changes the digest, and a
reader refuses artifacts that record the old one. A revision may also have a
supplementary regression set, versioned on its own and pinned beside the
vectors, which can grow after the revision ships without changing the
contract digest. Only tests read the vectors; they are not built into
docpresser. The pack reader, the oracle's own case reader and the oracle's
comparison are tested against both sets. The registry holds one revision of
each such component. Vectors detect drift; they do not prove the rules
correct.

Run manifests and reports record a coordinator SHA-256 that the process
reports about itself, read once per process. On Linux it is the digest of the
executing image. On other platforms it is the digest of the file at the
executable's path when first read; a replacement or modification of that file
is not detected, so the digest can differ from the running build if the
executable changes while docpresser runs. `run` and `verify` fail if the
executable cannot be read. The digest is never an attestation: a modified
coordinator can report any value.

## Out-of-process driver protocol and crash/OOM containment

Subject engines execute as separate OS processes invoked by
`internal/containment` and `internal/driver`. Rootless containers for
untrusted/C incumbent stress profiles are target design, not yet implemented.

- **Single-case containment mode (conformance, hostile/diabolical bombs,
  migration audits):** runs with a strict wall-clock timeout, an empty
  temporary working directory, a scrubbed environment, and capped output. An
  enforced OS memory/RSS ceiling, a read-only scratch directory, and network
  isolation are target design, not yet implemented. The parent coordinator owns the NDJSON evidence log outside the worker process. If
  a subject triggers `SIGSEGV`, `SIGABRT`, C-stack overflow, OOM-kill
  (`SIGKILL`), or timeout on a billion-laughs alias/entity bomb, the parent
  survives intact and records the exact wait status, signal, elapsed duration,
  and peak child RSS (`getrusage` on Unix; cgroup, Job Object, and `sysprims`
  evidence are target design).
- **Batch throughput mode (warm/cold latency & RSS telemetry on valid
  workloads):** streams a bounded trial manifest to the driver process over
  NDJSON stdin/stdout, recording per-iteration parse/emit/canonicalize nanos,
  output digest (so speed is never measured on a silently skipped or truncated
  parse), and child peak RSS.

Logical driver operations (each subject declares which operations it supports;
unimplemented operations record `unsupported`):

| Operation        | Input                                        | Output / Evidence                                                                    |
| ---------------- | -------------------------------------------- | ------------------------------------------------------------------------------------ |
| `load_value`     | raw bytes + profile limits/options           | canonical value digest or normalized value wire + structured error category/location |
| `load_events`    | raw bytes + profile limits                   | event count + canonical `structcorpus-events/1` digest or structured error           |
| `emit_canonical` | raw bytes or canonical value + emit options  | emitted bytes SHA-256 + byte length + re-parse round-trip check                      |
| `project_ijson`  | raw bytes + limits/options                   | RFC 7493 I-JSON UTF-8 bytes SHA-256 or fail-closed refusal code                      |
| `project_jcs`    | raw bytes + format (`json`/`yaml`)           | RFC 8785 JCS UTF-8 bytes SHA-256 or fail-closed refusal code                         |
| `lint_migration` | raw bytes + dialect rule set (e.g. `yaml11`) | structured hazard findings with `line:column` spans                                  |
| `extract_text`   | document bytes + container limits (Wave 2/3) | extracted UTF-8 digest, structural metadata counts, or bounded refusal               |

## Four-axis verification and reporting (`verify` / `summarize`)

The independent oracle evaluates retained evidence across four distinct axes:

1. **`correctness`:** `pass`, `fail`, `unsupported`, or `inconclusive` against
   the pack's normative expectations (including detection of silent duplicate-key
   overwrites, float/integer corruption, or truncated multi-document streams).
   An observation must match its case's input digest, length and operation; an
   expected error phase must be the phase the subject reports.
2. **`containment`:** for containment cases and cases with budgets, reports the
   most severe outcome observed, in this order: `oom_killed`, `crash_signal`,
   `protocol_error` (malformed driver output), `timeout_exceeded`,
   `amplification_exceeded` (peak RSS, output or output/input ratio over its
   budget, or a containment case accepted without refusal), `inconclusive`
   when a budget went unmeasured (below), `refused_bounded` (a clean refusal
   was observed), `within_budget` (observations were checked against a budget
   and none breached it), `inconclusive` (containment was in scope but none of
   these was observed, for example every answer `unsupported`), or
   `not_applicable`. A budget is checked only against a measurement the
   observation carries. An observation records `peak_rss_bytes: null` when the
   platform does not report peak RSS, and `output_bytes: null` when an
   accepted answer established no output size. A retained `canonical_value`
   is output the subject returned. When `output_bytes` is at least its
   length, `output_bytes` is the exact output size. When `output_bytes` is
   `null` or smaller, the value's length is only a lower bound: it can prove
   an output or amplification breach but never compliance. An RSS, output or
   amplification budget without its measurement, or with only a lower bound
   that does not breach it, is counted as
   `budget_unmeasured` instead of `within_budget`, and any
   unmeasured budget makes the verdict `inconclusive` unless a more severe
   outcome was observed. A breach of another budget still counts.
3. **`migration_divergence`:** compares a target engine profile against a named
   incumbent baseline on dialect-sensitive inputs (for example YAML 1.2.2 Core
   versus `libyaml` YAML 1.1 scalars and `<<` merge keys), emitting categorized
   migration findings rather than pass/fail verdicts.
4. **`telemetry`:** reports input sizes, throughput (`MiB/s`, `docs/s`),
   `p50`/`p95`/`p99` latency, the largest measured `peak_rss_bytes` (`null`
   when no observation measured it), and the largest amplification ratio,
   `output_bytes / input_bytes`, over exact output sizes (`null` likewise).
   `max_amplification_ratio_lower_bound` is the largest ratio among
   observations whose output size is only a lower bound, rounded down to
   three decimal places so it never exceeds an actual ratio, and is never
   merged into the exact figure. Both appear alongside recorded host
   CPU/OS, binary SHA-256, library version,
   and toolchain metadata.

The overall verdict is `fail` if there is any finding or correctness failed,
`pass` only if correctness passed, and `inconclusive` otherwise: a run in which
every answer was `unsupported` is not a pass.
