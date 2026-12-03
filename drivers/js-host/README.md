# js-host driver

A standalone `docpresser-driver/v0` driver that runs a JavaScript subject
under a selected runtime environment. The bridge itself runs on Node and has
no npm dependencies; the subject runs in a separate host process.

```sh
node drivers/js-host/driver.mjs --subject <name|/absolute/dir> --env <environment> \
    [--browser </absolute/path/to/chrome-headless-shell>] \
    [--workerd </absolute/path/to/workerd>] \
    [--packages </absolute/dir/of/package/archives>]
```

The driver runs on macOS and Linux. Host supervision relies on POSIX process
groups, so on Windows the driver refuses to start (exit 2).

`--subject` is the name of a bundled subject under `subjects/`, or an
absolute path to a subject adapter directory. A relative path is refused,
because `docpresser run` starts the driver in a scratch directory.
`--packages` is the directory a package subject's archive is read from (see
below).

## Environments

| `--env`              | Host                                                                                      | Status      |
| -------------------- | ----------------------------------------------------------------------------------------- | ----------- |
| `node`               | `node <script>`                                                                           | implemented |
| `deno`               | `deno run --no-prompt --cached-only --no-config --no-lock <script>` (no permission flags) | implemented |
| `bun`                | `bun --no-install <script>`                                                               | implemented |
| `browser-strict-csp` | pinned chrome-headless-shell; page served with `default-src 'none'; script-src 'self'`    | implemented |
| `browser-csp-wasm`   | as above, with `script-src 'self' 'wasm-unsafe-eval'`                                     | implemented |
| `edge-isolate`       | pinned workerd; one worker, compatibility date 2026-11-01, no compatibility flags         | implemented |

The host runs with an empty environment except `HOME` and `TMPDIR` (the case
directory), `NO_COLOR`, and per-host settings (`DENO_DIR`,
`DENO_NO_UPDATE_CHECK` for Deno; `DO_NOT_TRACK` for Bun). The node, deno and
bun binaries are found on `PATH`. The browser and workerd are never found on
`PATH`, and no installed copy is used: the browser environments need
`--browser` and `edge-isolate` needs `--workerd`, each an absolute path to the
pinned build.

### Browser

The browser is Chrome for Testing's `chrome-headless-shell`, pinned per
platform in [`browser/chrome-headless-shell.pins`](browser/chrome-headless-shell.pins)
(macOS arm64 and Linux x64). Install it with:

```sh
mkdir /tmp/chs
drivers/js-host/browser/fetch-chrome-headless-shell.sh mac-arm64 /tmp/chs
```

The script downloads the archive, requires its SHA-256 to equal the pin,
extracts only its own directory, and prints the binary path to pass as
`--browser`. Chrome for Testing publishes no checksums, so each pin is the
digest of the archive as first downloaded; it pins that download and does not
authenticate it.

A load probe or a case runs alone in a fresh browser, started with
`--remote-debugging-pipe`, a new profile directory and no extensions. The
handshake's controls run together in one such browser, each page in its own
browser context; that browser never loads subject code.
The driver serves the case directory on 127.0.0.1 (an ephemeral port) with
the environment's exact `Content-Security-Policy` header, and the page
(`index.html`) loads the shim (or control) as a module. The input is a
generated ES module; the page makes no other requests (the load probe's
requests are recorded in the facts line). The result line reaches the driver
through a binding added over the DevTools protocol before navigation, never
through stdout. The browser runs under the same supervisor and process-group
model as the other hosts, so its whole process tree ends with the run. An
uncaught exception in the page, a page crash, or a browser that exits before
the page finishes makes the run abnormal, like a host that exits non-zero.
Only the driver's own deadline makes a run time out.

Timing in a browser run: a page must report its result before its result
deadline, which is the run's deadline minus the settle window (below), so an
accepted result always keeps its full settle window. Once a page has
reported, no deadline applies to it; only a page that had not reported when
its result deadline passed is timed out, and in the handshake's shared
control browser a later control timing out does not affect an earlier one.
When the last page has settled, the driver ends the browser itself; that
shutdown is neither a timeout nor a crash, and a settled page is judged on
what happened within its own window.

Policy violations are evidence from the browser itself, not from the page:
the driver enables the DevTools `Audits` domain and records each
`ContentSecurityPolicyIssue` the browser reports (violated directive,
violation type, blocked URL when there is one, and whether it was enforced).

A load probe or a case has its browser to itself, so every target that
appears in that browser counts for the run: the page, iframes, and dedicated,
shared and service workers. Each target is attached as it starts and held
until its reporting is enabled, so it cannot run code unobserved; its policy
violations, uncaught exceptions and crash count as the run's. Service workers
are refused: a service worker is never resumed, so its code never runs, and
it is recorded as a `ServiceWorkerRefused` violation. In the controls'
shared browser each control's events count for that control, and controls
start no other targets: any other target that appears there is held and
fails every control. Page script can neither forge such a report nor hide one, for
example by stopping the `securitypolicyviolation` event. After the page's
result, the browser stays open for a short settle window (250 ms) so that
reports queued behind the result arrive. A target that starts during the
window extends it until a full window has passed since that target was
resumed, within the run's deadline: if the deadline arrives first, the window
closes there and the page is judged on what was recorded so far. A page that
has reported is never timed out. Nothing that arrives for a page after its
settle window (a policy violation, an exception, a crash) is recorded.

What is not observed: the pinned build reports no crash for a dedicated
worker or a worklet (the `Inspector` domain is not available on those
targets). A dedicated worker that exhausted its heap produced no exception,
crash or detach event before the page closed, and its page received no error
event. A subject whose worker dies that way is answered `ok` if the subject
itself answers; a page crash, and an uncaught exception in any target, are
observed.

### Edge isolate

The edge isolate is workerd, pinned per platform in
[`workerd/workerd.pins`](workerd/workerd.pins) (macOS arm64 and Linux x64).
Install it with:

```sh
mkdir /tmp/workerd
drivers/js-host/workerd/fetch-workerd.sh darwin-arm64 /tmp/workerd
```

The script downloads the npm package archive `@cloudflare/workerd-<platform>`,
requires its SHA-256 to equal the pin, extracts only `package/bin/workerd`,
and prints the binary path to pass as `--workerd`. When the pins were made,
each archive matched the registry's integrity value and its registry
signature and build provenance attestation verified; the pin file records
the details.

Each run (a control, the load probe or a case) starts a fresh workerd with a
generated configuration: one worker whose modules are the run's files (the
shim, the subject's files, the input module), compatibility date 2026-11-01,
and no compatibility flags (in particular, not `nodejs_compat`). workerd
listens on a unix socket in the run's directory; the driver sends one
request carrying the run's nonce and reads the result line from the
response, then ends workerd. A response other than HTTP 200, or workerd
ending before it answers, makes the run abnormal. Results are labeled
"workerd <version>, compatibility date <date>"; they describe workerd, not
any hosted service built on it. The facts line records the compatibility
date and flags (declared) and the load probe's configuration digest
(observed).

At this compatibility date workerd provides some `node:` modules by default,
including a `node:fs` backed by its own virtual file system, which cannot
reach the host's files. workerd refuses code generation (`eval`,
`new Function`, compiling WebAssembly from bytes) with an error, but reports
it nowhere outside the worker, and the error is one the subject can catch or
throw itself. So the edge isolate records no policy violations: a load that
fails this way is `failed`, with its error class and message, never
`refused_by_policy`, and a case is answered as the subject answers.

## Subject adapters

A subject directory holds:

- `subject.json`: `id`, `version`, `entry`, `formats`, `operations`, and
  `codes`, which maps each refusal code the subject returns to a refusal
  class `{phase, kind}`. `checks` lists the classes the subject actually
  detects. `profiles`, when present, lists the request profiles the subject
  accepts, either as one list for every operation or as an object with a
  list per operation; `package`, when present, names a package archive
  (below).
- the entry module named by `entry`: a pure ES module with no `node:` imports
  and no filesystem or network access. It exports `describe()`, returning
  `{ id, version }`, and one function per operation (`projectJcs` for
  `project_jcs`, `projectIjson` for `project_ijson`, `loadValue` for
  `load_value`), called as
  `fn(bytes, { profile })`. An operation returns
  `{ ok: true, bytes: Uint8Array, documents? }` or
  `{ ok: false, code, limit? }`. `documents`, a non-negative integer, is the
  response's `document_count` (omitted when 0); without it the count is 1.

A request whose `profile` is not in the subject's `profiles` for its operation is answered
`unsupported` with `error_code` `unsupported_profile`, without starting the
host. A request without a profile reaches the subject with `profile: ""`,
and the subject uses its own defaults.

### Package subjects

A subject can run a published or locally packed package without bundling it.
`subject.json` names the archive (a gzipped tar, as `npm pack` writes) and its
digest:

```json
"package": {
  "file": "name-1.2.3.tgz",
  "sha256": "<64 lowercase hex digits>",
  "source": { "version": "1.2.3", "integrity": "..." }
}
```

`source` is optional and free-form (string values only); it is recorded as
declared. The archive is read from the `--packages` directory when the
subject loads, before any host runs. An archive that does not match `sha256`
is refused (exit 2). The bridge reads the archive itself, without `tar`: it
accepts only regular files and directories under the archive's `package/`
directory, at plain relative paths, and refuses the whole archive for an
absolute path, a `.` or `..` segment, a path outside `package/`, a link or
any other entry type, a repeated path or a path below a file, or more than
64 MiB unpacked. A subject directory with its own `package` entry is
refused.

For each case and the load probe, the bridge writes the archive's files
(without the `package/` prefix) to `subject/package/` in the case directory:
each file created exclusively, then every file and directory made read-only.
The entry imports the package by relative path, for example
`./package/dist/index.js`; there is no `node_modules` resolution and no
network access. The facts line records the archive's file name, its sha256
as the bridge computed it, its file count and the declared `source`.

### Bundled subjects

- `subjects/baseline-jcs/` is a small RFC 8785 reference built on
  `JSON.parse`. It shows that an environment runs plain ES modules. It is not
  a conformance target; its entry module lists what it does and does not
  check.
- `subjects/canonprims-ts/` runs the canonprims TypeScript package built
  without WebAssembly (`project_jcs`). The archive is built from the head of
  [canonprims pull request 26](https://github.com/3leaps/canonprims/pull/26),
  commit `6e08850`, before release. **Before this subject is published it
  must be retargeted to the released `@3leaps/canonprims` 0.2.0 from npm:
  its version and `dist.integrity` in `subject.json`, and the version in
  `entry.mjs`.** Request profiles map to canonprims limits; refusal codes
  pass through.
- `subjects/yamlprims-ts/` runs `@3leaps/yamlprims` 0.3.1 from npm. The
  package compiles WebAssembly when it is imported, so environments that
  refuse WebAssembly compilation refuse or fail its load.
  - `load_value` answers as the native yamlprims driver does: the documents
    in the docpresser value notation, as compact JSON with sorted keys, and
    the document count. Stream profiles (`yaml-core`,
    `yamlprims-core-stream`) read every document; the others read one.
  - `project_ijson` returns I-JSON in source member order, not the RFC 8785
    member sort, so the subject does not offer `project_jcs`. Profiles that
    keep `<<` as a key are not offered for it: the I-JSON projection refuses
    them.
  - A `type` refusal from the I-JSON projection is classed by its detail: no
    document is a structure refusal; a non-string key or a noncharacter is
    a value refusal; any other detail is answered with the generic code
    `type` in the value phase.

The package archives are not in the repository.

## Handshake

The handshake:

1. runs the environment controls (below) under the host;
2. runs a runtime probe, a module that only reports the runtime's name and
   version;
3. loads the subject once and checks that `describe()` matches
   `subject.json`;
4. prints the handshake reply on stdout.

A runtime or load probe whose host exits non-zero or by a signal, or that
returns anything other than exactly one well-formed result line, refuses the
handshake. The controls and probes share one 9-second budget, inside the
coordinator's 10-second handshake timeout; each run may use what is left of
it.

In the browser environments the runtime facts are the browser's
`Browser.getVersion` reply, taken from the controls' browser (which runs
only control code), and the facts line also records the
Content-Security-Policy header. The load outcome is `refused_by_policy`, with
the violated directive, violation type and blocked URL, only when the browser
reported a policy violation while the subject loaded; otherwise a failed load
is `failed`, with its error class. A case whose subject is refused this way is
answered `unsupported` with `error_code` `subject_refused_by_policy`. A case
during which the browser reported any policy violation is not recorded as an
answer, whatever the subject returned: it is answered `unsupported` with
`error_code` `policy_violation`, and the violations are written to stderr.

The coordinator rejects unknown handshake fields, so the recorded facts go to
stderr as one JSON line prefixed `js-host-facts: `: the environment, host
binary path and sha256, environment keys, runtime name and version as
reported by the runtime probe, subject identity, entry name and entry sha256,
the load outcome, the load probe's exit status and policy violations, and
every control result with its host's exit status. Each of those host records
includes the exact command line that run started. Each fact carries its provenance
(`declared`, `bridge-observed` or `host-reported`). `docpresser run` does not
record stderr; copy the line into the run's packet.

Every stderr line goes through one writer (`lib/stderr.mjs`). The
coordinator reads the phrases "out of memory", "memoryerror" and "cannot
allocate memory" on a driver's stderr, case-insensitively, as an
out-of-memory kill, and nothing a subject, a subject adapter or a host
provides may select that verdict. So:

- messages are driver-authored constants;
- every other value (subject and manifest text, paths, parse messages, host
  and supervisor output) is written as lowercase hexadecimal of its UTF-8
  bytes, in a field whose name ends in `_hex`. In the facts line this applies
  to every string except the values of `environment`, `provenance` and
  `outcome`, which the driver authors from a fixed vocabulary. Numbers,
  booleans and null are written as they are;
- as a final guard, a line that still contains a phrase is replaced by
  `js-host: stderr line withheld {"line_hex":"..."}`.

The hexadecimal alphabet cannot spell any phrase (base64's can). The list of
phrases is checked against containment's by a Go test. Node's own warning and
uncaught-error output is routed through the same writer.

A subject that fails to load does not fail the handshake. The load outcome
and error class are recorded in the facts line, and every case is answered
`unsupported`: with `error_code` `subject_refused_by_policy` when the browser
reported a policy violation during the load, and `subject_load_failed`
otherwise.

## Controls

Each control is a small module run by the host exactly like a case. It passes
only when it gives its expected result for the expected reason: a control
expected to run must report the exact value its operation computes. Every
control must also terminate normally (exit 0, no signal) with exactly one
well-formed result line; a missing, duplicated or malformed line fails it.
Any failed control refuses the handshake, so nothing is recorded for that
environment.

| Control                                        | node               | deno               | bun                |
| ---------------------------------------------- | ------------------ | ------------------ | ------------------ |
| trivial module (`6 * 7`)                       | runs: `42`         | runs: `42`         | runs: `42`         |
| `new WebAssembly.Module` (8-byte empty module) | runs: `true`       | runs: `true`       | runs: `true`       |
| indirect `eval`                                | runs: `2`          | runs: `2`          | runs: `2`          |
| `new Function`                                 | runs: `3`          | runs: `3`          | runs: `3`          |
| `import("node:fs")`                            | runs: `"function"` | runs: `"function"` | runs: `"function"` |

In the browser environments a refusal counts only with exactly the expected
policy violations, as the browser reported them (violated directive,
violation type, blocked URL), and a control expected to run must cause none.
A control page with an uncaught exception or a crash fails:

| Control                  | `browser-strict-csp`                                                                                                            | `browser-csp-wasm`         |
| ------------------------ | ------------------------------------------------------------------------------------------------------------------------------- | -------------------------- |
| trivial module           | runs: `42`, no violation                                                                                                        | runs: `42`, no violation   |
| `new WebAssembly.Module` | refused: `CompileError`, violation `script-src` / `kWasmEvalViolation`                                                          | runs: `true`, no violation |
| indirect `eval`          | refused: `EvalError`, violation `script-src` / `kEvalViolation`                                                                 | same as strict             |
| `new Function`           | refused: `EvalError`, violation `script-src` / `kEvalViolation`                                                                 | same as strict             |
| `import("node:fs")`      | fails: `TypeError` "Failed to fetch dynamically imported module", violation `script-src-elem` / `kURLViolation`, blocked `node` | same as strict             |

In the edge isolate there is no policy report; a refusal counts only with the
exact error workerd throws:

| Control                  | `edge-isolate`                                                                              |
| ------------------------ | ------------------------------------------------------------------------------------------- |
| trivial module           | runs: `42`                                                                                  |
| `new WebAssembly.Module` | refused: `CompileError` "WebAssembly.Module(): Wasm code generation disallowed by embedder" |
| indirect `eval`          | refused: `EvalError` "Code generation from strings disallowed for this context"             |
| `new Function`           | refused: `EvalError` "Code generation from strings disallowed for this context"             |
| `import("node:fs")`      | runs: `"function"` (workerd's virtual file system)                                          |

## Trust model

A subject is trusted only for its own answer. It computes its result, so a
subject that rewrites its own result line gains nothing it could not get by
returning those bytes; the answer is judged against the pack's expectations.
The hardening of the result path (below) protects against accidental
interference, such as a subject writing to the console. It is not a security
boundary against a deliberately adversarial subject, which shares the host
process and can, for example, replace Node's internal write binding.

The controls, the runtime facts and other cases are produced without loading
the subject into the process that produces them: each control and the
runtime probe runs in a fresh directory without the subject (in the browser
environments, the controls run in their own browser), and every case runs in
its own host process. The host binary, command line,
environment and entry digests in the facts line are observed by the driver
itself. The load outcome (`load` and `load_probe` in the facts line) is the
exception: it comes from the load probe, which imports the subject, so a
subject that fails at load time contributes its error class and message
(hex-encoded) to the facts line. The process-tree and exit-status rules
below hold whatever the subject does.

## Cases

Each case runs in a fresh host process, in a new directory holding a copy of
the subject directory, the shim, the host's result transport, `case.mjs` and
`input.mjs` (the input as a base64 literal, so the subject needs no file
access). `case.mjs` imports exactly the entry named in `subject.json`, and the
bridge checks that the copied entry has the sha256 it recorded.

### Result path

The subject runs in the same realm as the shim, so the shim fixes everything
it needs before it imports the subject:

- the per-case nonce arrives on the host's stdin and is read to the end
  before the subject loads, so the subject cannot read it;
- the result line is written by the host's transport module (`node:fs` for
  node and bun, `Deno.stdout` for deno), whose functions were bound before
  the subject loaded, so replacing `console`, `process.stdout`, `fs` exports
  or `Deno.stdout` does not intercept or suppress it;
- the line is built from primitives, captured functions and literal arrays,
  never `JSON.stringify`, `toJSON`, `btoa` or prototype methods;
- output bytes are accepted only from a genuine `Uint8Array`, checked and
  copied with captured typed-array intrinsics.

The bridge accepts exactly one line tagged with the nonce and no malformed
tagged line.

### Process tree

Each host runs under a small supervisor (`lib/supervisor.mjs`) that leads its
own process group. When the host exits, the supervisor reports its exit
status on a separate pipe and kills the whole group, so a descendant that
still holds the output pipes cannot delay or outlive the case. If the driver
itself goes away, including by `SIGKILL` from the coordinator, the supervisor
kills the group. It notices in two independent ways: its stdin from the
driver ends, closes or fails, and a 100 ms poll finds the driver's pid
(passed as `--bridge-pid`) gone or its own parent changed. The driver also kills every
live group when it exits or receives `SIGTERM`, `SIGINT` or `SIGHUP`. A host
that leaves its process group on purpose (`setsid`) is not contained; OS-level
isolation is outside this driver.

### Answers

- Output: the bridge computes `output_sha256` and `output_bytes`. It also
  sets `canonical_value` when the output is 4096 bytes or fewer and valid
  UTF-8, including an empty output (`""`); otherwise `canonical_value` is
  omitted.
- Refusal: `status: "error"`, with `error_phase` and `error_code` from the
  subject's code map; a code mapped to the `limit` phase is answered
  `status: "refused_bounded"`, as the native drivers do. A `limit` name the
  subject returns has no field in a v0 response and is not reported. The v0 observation schema has no `value` phase, so
  value-class refusals (`lone_surrogate`, `noncharacter`,
  `integer_outside_binary64`, `non_finite_number`) are reported with
  `error_phase: "resolution"`.
- Unsupported operation or format: answered without starting the host.
- Abnormal host termination is never an answer, whatever the host printed.
  The driver writes the host's status to stderr as one line prefixed
  `js-host-host-failure: `. A host killed by a fatal signal is mirrored: the
  driver dies by the same signal. A host exit code is never mirrored: the
  driver exits 3, so a host cannot choose a code the coordinator reads as an
  out-of-memory kill (137). The host's code is in the failure line.
- Not a subject answer: a subject exception, an unmapped code, a malformed
  result, or a missing result exits 3 with no stdout, so the run records a
  crash rather than a refusal.
- Deadline: the bridge kills the host's group shortly before the case's
  `max_wall_ms` (5 seconds by default), then waits past it. Under
  containment the coordinator's own timeout ends the driver and is recorded
  as `timeout_exceeded`, with no host left running. Run on its own, the
  driver exits 124 after the wait.

## Tests

```sh
make driver-js-host
```

Deno and Bun cases are skipped when those runtimes are not installed. The
browser tests need the pinned browser and the edge tests the pinned workerd:
set `JS_HOST_TEST_BROWSER` and `JS_HOST_TEST_WORKERD` to the binary paths the
fetch scripts printed; without them those tests are skipped, with that
reason. The package mechanism is tested offline with archives the tests
build; the bundled package subjects' tests need their archives: set
`JS_HOST_TEST_SUBJECTS` to the directory holding them, or they are skipped. Both fetch scripts' offline tests run with the target. Each
test file fails if a supervisor outlives the driver that started it, and the
target then fails if any supervisor of this checkout, or any process of the
browser in `JS_HOST_TEST_BROWSER` or the workerd in `JS_HOST_TEST_WORKERD`, is
still running. Tests
clean up only the processes they recorded, or groups led by this checkout's
supervisor.
