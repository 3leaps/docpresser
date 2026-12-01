# js-host driver

A standalone `docpresser-driver/v0` driver that runs a JavaScript subject
under a selected runtime environment. The bridge itself runs on Node and has
no npm dependencies; the subject runs in a separate host process.

```sh
node drivers/js-host/driver.mjs --subject <name|/absolute/dir> --env <environment>
```

`--subject` is the name of a bundled subject under `subjects/`, or an
absolute path to a subject adapter directory. A relative path is refused,
because `docpresser run` starts the driver in a scratch directory.

## Environments

| `--env`                                                  | Host command                                                                              | Status                                                    |
| -------------------------------------------------------- | ----------------------------------------------------------------------------------------- | --------------------------------------------------------- |
| `node`                                                   | `node <script>`                                                                           | implemented                                               |
| `deno`                                                   | `deno run --no-prompt --cached-only --no-config --no-lock <script>` (no permission flags) | implemented                                               |
| `bun`                                                    | `bun --no-install <script>`                                                               | implemented                                               |
| `browser-strict-csp`, `browser-csp-wasm`, `edge-isolate` |                                                                                           | not implemented in this build; the handshake refuses them |

The host runs with an empty environment except `HOME` and `TMPDIR` (the case
directory), `NO_COLOR`, and per-host settings (`DENO_DIR`,
`DENO_NO_UPDATE_CHECK` for Deno; `DO_NOT_TRACK` for Bun). The host binary is
found on `PATH`.

## Subject adapters

A subject directory holds:

- `subject.json`: `id`, `version`, `entry`, `formats`, `operations`, and
  `codes`, which maps each refusal code the subject returns to a refusal
  class `{phase, kind}`. `checks` lists the classes the subject actually
  detects.
- the entry module named by `entry`: a pure ES module with no `node:` imports
  and no filesystem or network access. It exports `describe()`, returning
  `{ id, version }`, and one function per operation (`projectJcs(bytes)` for
  `project_jcs`). An operation returns `{ ok: true, bytes: Uint8Array }` or
  `{ ok: false, code, limit? }`.

`subjects/baseline-jcs/` is a small RFC 8785 reference built on `JSON.parse`.
It shows that an environment runs plain ES modules. It is not a conformance
target; its entry module lists what it does and does not check.

## Handshake

The handshake:

1. runs the environment controls (below) under the host;
2. loads the subject once and checks that `describe()` matches
   `subject.json`;
3. prints the handshake reply on stdout.

The coordinator rejects unknown handshake fields, so the recorded facts go to
stderr as one JSON line prefixed `js-host-facts: `: the environment, host
binary path and sha256, command line, environment keys, runtime name and
version as reported by the host, subject identity and entry sha256, the load
outcome, and every control result. Each fact carries its provenance
(`declared`, `bridge-observed` or `host-reported`). `docpresser run` does not
record stderr; copy the line into the run's packet.

A subject that fails to load does not fail the handshake. The load outcome
and error class are recorded in the facts line, and every case is answered
`unsupported` with `error_code` `subject_load_failed`.

## Controls

Each control is a small module run by the host exactly like a case. It passes
only when it gives its expected result for the expected reason: a control
expected to run must exit 0 and report the exact value its operation
computes. A missing, duplicated or malformed result fails it. Any failed
control refuses the handshake, so nothing is recorded for that environment.

| Control                                        | node               | deno               | bun                |
| ---------------------------------------------- | ------------------ | ------------------ | ------------------ |
| trivial module (`6 * 7`)                       | runs: `42`         | runs: `42`         | runs: `42`         |
| `new WebAssembly.Module` (8-byte empty module) | runs: `true`       | runs: `true`       | runs: `true`       |
| indirect `eval` and `new Function`             | runs: `5`          | runs: `5`          | runs: `5`          |
| `import("node:fs")`                            | runs: `"function"` | runs: `"function"` | runs: `"function"` |

## Cases

Each case runs in a fresh host process, in a new directory holding the
subject copy, a shim, `case.mjs` and `input.mjs` (the input as a base64
literal, so the subject needs no file access). The shim prints one result
line tagged with a per-case nonce; other console output is ignored.

- Output: the bridge computes `output_sha256` and `output_bytes`. For outputs
  of 4096 bytes or fewer it also sets `canonical_value`.
- Refusal: `status: "error"`, with `error_phase` and `error_code` from the
  subject's code map. The v0 observation schema has no `value` phase, so
  value-class refusals (`lone_surrogate`, `noncharacter`,
  `integer_outside_binary64`, `non_finite_number`) are reported with
  `error_phase: "resolution"`.
- Unsupported operation or format: answered without starting the host.
- Not a subject answer: a subject exception, an unmapped code, a malformed
  result, or a missing result exits 3 with no stdout, so the run records a
  crash rather than a refusal.
- Deadline: the host stays in the driver's process group, so the
  coordinator's timeout kills it. The bridge also kills the host 1 second
  after the case's `max_wall_ms` (5 seconds by default) and exits 124.

## Tests

```sh
make driver-js-host
```

Deno and Bun cases are skipped when those runtimes are not installed.
