// js-host bridge: runs a pure ES-module subject under a selected JavaScript
// runtime environment and answers docpresser-driver/v0.
import { spawn } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

import {
	CONTROL_EXPECTATIONS,
	CONTROL_SOURCES,
	evaluateControl,
	RUNTIME_PROBE_SOURCE,
} from "./controls.mjs";

export const PROTOCOL_VERSION = "docpresser-driver/v0";

const LIB_DIR = path.dirname(fileURLToPath(import.meta.url));
export const DRIVER_DIR = path.dirname(LIB_DIR);
const SHIM_PATH = path.join(LIB_DIR, "shim.mjs");
const SUPERVISOR_PATH = path.join(LIB_DIR, "supervisor.mjs");

// Environments this build implements, and the ones it names but refuses.
export const ENVIRONMENTS = ["node", "deno", "bun"];
export const PLANNED_ENVIRONMENTS = [
	"browser-strict-csp",
	"browser-csp-wasm",
	"edge-isolate",
];

// Host command lines. The script path is appended. Deno runs with no
// permission flags, so file, network, environment and subprocess access are
// denied, and it never fetches or prompts. transport names the result
// transport copied into each case directory.
const HOSTS = {
	node: { binary: "node", args: [], transport: "transport-node.mjs" },
	deno: {
		binary: "deno",
		args: ["run", "--no-prompt", "--cached-only", "--no-config", "--no-lock"],
		transport: "transport-deno.mjs",
	},
	bun: {
		binary: "bun",
		args: ["--no-install"],
		transport: "transport-node.mjs",
	},
};

// Per-run deadlines. A handshake runs four controls and a load probe and must
// finish inside the coordinator's 10-second handshake timeout.
const HANDSHAKE_RUN_DEADLINE_MS = 1500;
// After a group kill, wait at most this long for the pipes to close.
const CLOSE_GRACE_MS = 2000;

// Only these variables reach the host. HOME and TMPDIR point at the case
// directory; nothing from the coordinator's environment passes through.
function hostEnv(env, caseDir) {
	const base = { HOME: caseDir, TMPDIR: caseDir, NO_COLOR: "1" };
	if (env === "deno") {
		return {
			...base,
			DENO_DIR: path.join(caseDir, ".deno"),
			DENO_NO_UPDATE_CHECK: "1",
		};
	}
	if (env === "bun") {
		return { ...base, DO_NOT_TRACK: "1" };
	}
	return base;
}

// Error-phase vocabulary of the v0 observation schema. structcorpus JSON
// classes map onto it; its "value" phase has no v0 equivalent and is reported
// as "resolution" until the schema gains it.
const V0_PHASE = {
	input: "input",
	syntax: "syntax",
	value: "resolution",
	structure: "structure",
	limit: "limit",
};

// BridgeError ends the driver with exitCode and no stdout. A host that
// terminated abnormally is mirrored instead: hostSignal re-raises the host's
// signal on the driver, so the coordinator records the same signal. holdMs
// keeps the driver alive first (see the case deadline).
export class BridgeError extends Error {
	constructor(message, exitCode = 3, extra = {}) {
		super(message);
		this.name = "BridgeError";
		this.exitCode = exitCode;
		this.hostSignal = extra.hostSignal || null;
		this.holdMs = extra.holdMs || 0;
		this.failure = extra.failure || null;
	}
}

// hex encodes text that comes from a subject or a host (messages, error
// classes, codes, stderr) as lowercase hexadecimal of its UTF-8 bytes. Such
// text is never written to the driver's stderr verbatim: the coordinator
// matches phrases there ("out of memory", "memoryerror", "cannot allocate
// memory", case-insensitively) when it classifies a run. The alphabet 0-9a-f
// cannot spell any of them; base64's alphabet can.
export function hex(text) {
	return Buffer.from(String(text ?? ""), "utf8").toString("hex");
}

function sha256Hex(data) {
	return crypto.createHash("sha256").update(data).digest("hex");
}

// Process groups of supervisors still running. They are killed when the
// driver exits or is asked to terminate, so no host outlives the driver.
const liveGroups = new Set();

function killGroup(pgid) {
	try {
		process.kill(-pgid, "SIGKILL");
	} catch {
		// already gone
	}
	liveGroups.delete(pgid);
}

function killAllGroups() {
	for (const pgid of [...liveGroups]) {
		killGroup(pgid);
	}
}

process.on("exit", killAllGroups);
for (const sig of ["SIGTERM", "SIGINT", "SIGHUP"]) {
	process.on(sig, () => {
		killAllGroups();
		process.removeAllListeners(sig);
		process.kill(process.pid, sig);
	});
}

// resolveBinary finds the host executable on PATH and returns its real path.
export function resolveBinary(name) {
	for (const dir of (process.env.PATH || "").split(path.delimiter)) {
		if (!dir) {
			continue;
		}
		const candidate = path.join(dir, name);
		try {
			fs.accessSync(candidate, fs.constants.X_OK);
			if (fs.statSync(candidate).isFile()) {
				return fs.realpathSync(candidate);
			}
		} catch {
			// not here
		}
	}
	return null;
}

// loadSubject reads a subject adapter directory. A bare name selects a
// bundled subject under subjects/; anything else must be an absolute path.
export function loadSubject(arg) {
	let dir;
	if (/^[a-z0-9][a-z0-9-]*$/.test(arg)) {
		dir = path.join(DRIVER_DIR, "subjects", arg);
	} else if (path.isAbsolute(arg)) {
		dir = arg;
	} else {
		throw new BridgeError(
			`--subject must be a bundled subject name or an absolute path: ${arg}`,
			2,
		);
	}
	const manifestPath = path.join(dir, "subject.json");
	let manifest;
	try {
		manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
	} catch (err) {
		throw new BridgeError(`cannot read ${manifestPath}: ${err.message}`, 2);
	}
	for (const field of ["id", "version", "entry"]) {
		if (typeof manifest[field] !== "string" || manifest[field] === "") {
			throw new BridgeError(
				`subject.json: ${field} must be a non-empty string`,
				2,
			);
		}
	}
	for (const field of ["formats", "operations"]) {
		if (!Array.isArray(manifest[field]) || manifest[field].length === 0) {
			throw new BridgeError(
				`subject.json: ${field} must be a non-empty array`,
				2,
			);
		}
	}
	if (manifest.codes === null || typeof manifest.codes !== "object") {
		throw new BridgeError(
			"subject.json: codes must map each subject code to {phase, kind}",
			2,
		);
	}
	for (const [code, mapped] of Object.entries(manifest.codes)) {
		if (
			!mapped ||
			!Object.hasOwn(V0_PHASE, mapped.phase) ||
			typeof mapped.kind !== "string"
		) {
			throw new BridgeError(
				`subject.json: code ${code} has no valid {phase, kind} mapping`,
				2,
			);
		}
	}
	// The entry is a plain .mjs file name in the subject directory.
	if (!/^[A-Za-z0-9][A-Za-z0-9._-]*\.mjs$/.test(manifest.entry)) {
		throw new BridgeError(
			"subject.json: entry must be a .mjs file name in the subject directory",
			2,
		);
	}
	const entryPath = path.join(dir, manifest.entry);
	let entryBytes;
	try {
		entryBytes = fs.readFileSync(entryPath);
	} catch (err) {
		throw new BridgeError(
			`cannot read subject entry ${entryPath}: ${err.message}`,
			2,
		);
	}
	return { dir, manifest, entryPath, entrySha256: sha256Hex(entryBytes) };
}

export function resolveHost(env) {
	if (PLANNED_ENVIRONMENTS.includes(env)) {
		throw new BridgeError(
			`environment ${env} is not implemented in this build`,
			2,
		);
	}
	if (!ENVIRONMENTS.includes(env)) {
		throw new BridgeError(
			`unknown environment ${JSON.stringify(env)} (want one of ${ENVIRONMENTS.join(", ")})`,
			2,
		);
	}
	const spec = HOSTS[env];
	const binary = resolveBinary(spec.binary);
	if (binary === null) {
		throw new BridgeError(`host runtime ${spec.binary} is not on PATH`, 2);
	}
	return { env, binary, args: spec.args, transport: spec.transport };
}

function makeWorkDir() {
	return fs.mkdtempSync(path.join(os.tmpdir(), "js-host-"));
}

function removeWorkDir(dir) {
	try {
		fs.rmSync(dir, { recursive: true, force: true });
	} catch {
		// best effort; the containment scratch directory is removed anyway
	}
}

// runHost runs one script under the host, inside a supervisor that leads its
// own process group (see supervisor.mjs). On the deadline or an output
// overflow the whole group is killed. The result includes the host's exit
// status as the supervisor observed it (status), or null when there is none.
export function runHost(
	host,
	workDir,
	script,
	nonce,
	deadlineMs,
	maxStdoutBytes = 256 * 1024 * 1024,
) {
	return new Promise((resolve) => {
		const supervisor = spawn(
			process.execPath,
			[SUPERVISOR_PATH, "--bridge-pid", String(process.pid)],
			{
				cwd: workDir,
				env: {},
				detached: true,
				stdio: ["pipe", "pipe", "pipe", "pipe"],
			},
		);
		const pgid = supervisor.pid;
		if (pgid !== undefined) {
			liveGroups.add(pgid);
		}
		const out = [];
		let outBytes = 0;
		let overflow = false;
		let err = "";
		let statusText = "";
		let timedOut = false;
		let finished = false;
		let graceTimer = null;

		const finish = (spawnError) => {
			if (finished) {
				return;
			}
			finished = true;
			clearTimeout(deadline);
			clearTimeout(graceTimer);
			if (pgid !== undefined) {
				killGroup(pgid);
			}
			for (const stream of supervisor.stdio) {
				stream?.destroy();
			}
			let status = null;
			const line = statusText.split("\n")[0];
			if (line) {
				try {
					status = JSON.parse(line);
				} catch {
					status = null;
				}
			}
			const prefix = `JSHOST:${nonce}:`;
			const results = [];
			let malformed = 0;
			for (const l of Buffer.concat(out).toString("utf8").split("\n")) {
				if (!l.startsWith(prefix)) {
					continue;
				}
				try {
					results.push(JSON.parse(l.slice(prefix.length)));
				} catch {
					malformed++;
				}
			}
			resolve({
				status,
				timedOut,
				overflow,
				spawnError: spawnError || status?.spawn_error || null,
				pid: pgid,
				results,
				malformed,
				stderr: err.slice(0, 8192),
			});
		};
		const killAndFinishSoon = () => {
			if (pgid !== undefined) {
				killGroup(pgid);
			}
			graceTimer = setTimeout(() => finish(null), CLOSE_GRACE_MS);
		};
		const deadline = setTimeout(() => {
			timedOut = true;
			killAndFinishSoon();
		}, deadlineMs);

		supervisor.stdout.on("data", (chunk) => {
			outBytes += chunk.length;
			if (outBytes > maxStdoutBytes) {
				if (!overflow) {
					overflow = true;
					killAndFinishSoon();
				}
				return;
			}
			out.push(chunk);
		});
		supervisor.stderr.on("data", (chunk) => {
			if (err.length < 8192) {
				err += chunk.toString("utf8");
			}
		});
		supervisor.stdio[3].on("data", (chunk) => {
			statusText += chunk.toString("utf8");
		});
		supervisor.stdin.on("error", () => {});
		supervisor.on("error", (e) => finish(e.message));
		supervisor.on("close", () => finish(null));
		supervisor.stdin.write(
			`${JSON.stringify({
				binary: host.binary,
				args: [...host.args, script],
				cwd: workDir,
				env: hostEnv(host.env, workDir),
				hostStdin: `${nonce}\n`,
			})}\n`,
		);
	});
}

// abnormal describes a host that did not exit normally, or null.
export function abnormal(observed) {
	if (observed.timedOut) {
		return "deadline exceeded";
	}
	if (observed.overflow) {
		return "output exceeded the bridge cap";
	}
	if (observed.spawnError) {
		return `host failed to start: ${observed.spawnError}`;
	}
	if (observed.status === null) {
		return "no exit status from the host supervisor";
	}
	if (observed.status.signal) {
		return `host killed by ${observed.status.signal}`;
	}
	if (observed.status.exit_code !== 0) {
		return `host exited ${observed.status.exit_code}`;
	}
	return null;
}

function newNonce() {
	return crypto.randomBytes(16).toString("hex");
}

// prepareCase writes the case directory: case.mjs, input.mjs, the shim, the
// host's transport and a copy of the subject directory. It checks that the
// copied entry is the one loadSubject hashed.
function prepareCase(workDir, subject, host, mode, operation, input) {
	const entry = `./subject/${subject.manifest.entry}`;
	fs.writeFileSync(
		path.join(workDir, "case.mjs"),
		// A literal import specifier: Deno admits statically known local
		// modules without read permission.
		`export const entry = ${JSON.stringify(entry)};\nexport const loadEntry = () => import(${JSON.stringify(entry)});\nexport const mode = ${JSON.stringify(mode)};\nexport const operation = ${JSON.stringify(operation)};\n`,
	);
	fs.writeFileSync(
		path.join(workDir, "input.mjs"),
		`export const inputBase64 = ${JSON.stringify(Buffer.from(input).toString("base64"))};\n`,
	);
	fs.copyFileSync(SHIM_PATH, path.join(workDir, "shim.mjs"));
	fs.copyFileSync(
		path.join(LIB_DIR, host.transport),
		path.join(workDir, "transport.mjs"),
	);
	fs.cpSync(subject.dir, path.join(workDir, "subject"), { recursive: true });
	const copied = sha256Hex(
		fs.readFileSync(path.join(workDir, "subject", subject.manifest.entry)),
	);
	if (copied !== subject.entrySha256) {
		throw new BridgeError("the subject entry changed while it was copied");
	}
	return newNonce();
}

function hostStatusFact(observed) {
	return {
		exit_code: observed.status ? observed.status.exit_code : null,
		signal: observed.status ? observed.status.signal : null,
		timed_out: observed.timedOut,
		stderr_tail_hex: hex(observed.stderr.slice(-500)),
	};
}

// runControls runs every control expected for the environment. It returns the
// per-control results and whether all of them passed.
export async function runControls(host, expectations, sources) {
	expectations = expectations || CONTROL_EXPECTATIONS[host.env];
	sources = sources || CONTROL_SOURCES;
	const results = [];
	for (const [id, expected] of Object.entries(expectations)) {
		const workDir = makeWorkDir();
		try {
			const nonce = newNonce();
			const source = sources[id];
			if (typeof source !== "string") {
				results.push({
					id,
					expected,
					pass: false,
					reason: "no control source",
				});
				continue;
			}
			fs.writeFileSync(
				path.join(workDir, "control.mjs"),
				source.replaceAll("__NONCE__", nonce),
			);
			const observed = await runHost(
				host,
				workDir,
				"control.mjs",
				nonce,
				HANDSHAKE_RUN_DEADLINE_MS,
				1024 * 1024,
			);
			const verdict = evaluateControl(expected, observed);
			results.push({
				id,
				expected,
				observed_hex: hex(
					JSON.stringify(
						observed.results.length === 1
							? observed.results[0]
							: observed.results,
					),
				),
				host: hostStatusFact(observed),
				pass: verdict.pass,
				reason_hex: hex(verdict.reason),
			});
		} finally {
			removeWorkDir(workDir);
		}
	}
	return { results, pass: results.length > 0 && results.every((r) => r.pass) };
}

// runRuntimeProbe reads the runtime's name and version from a process that
// runs only the probe module, never subject code.
async function runRuntimeProbe(host) {
	const workDir = makeWorkDir();
	let observed;
	try {
		const nonce = newNonce();
		fs.writeFileSync(
			path.join(workDir, "runtime.mjs"),
			RUNTIME_PROBE_SOURCE.replaceAll("__NONCE__", nonce),
		);
		observed = await runHost(
			host,
			workDir,
			"runtime.mjs",
			nonce,
			HANDSHAKE_RUN_DEADLINE_MS,
			1024 * 1024,
		);
	} finally {
		removeWorkDir(workDir);
	}
	const failure = abnormal(observed);
	if (failure !== null) {
		return { error: `runtime probe: ${failure}` };
	}
	const got = observed.results.length === 1 ? observed.results[0] : null;
	if (
		got === null ||
		observed.malformed !== 0 ||
		got.name !== host.env ||
		typeof got.version !== "string" ||
		!/^\d{1,4}\.\d{1,4}\.\d{1,6}$/.test(got.version)
	) {
		return {
			error: `runtime probe returned an unexpected result (${hex(JSON.stringify(observed.results))})`,
		};
	}
	// Only the checked name and version are recorded as text; the V8 build
	// string is host text and is recorded hex-encoded.
	const runtime = { name: got.name, version: got.version };
	if (typeof got.v8 === "string") {
		runtime.v8_hex = hex(got.v8);
	}
	return { runtime };
}

// handshake runs the controls, a runtime probe and a load probe, and returns the handshake
// object plus the facts record written to stderr. controlSet overrides the
// expectations and sources (tests only); host may be a test host.
export async function handshake(subject, host, controlSet = {}) {
	const controls = await runControls(
		host,
		controlSet.expectations,
		controlSet.sources,
	);
	const facts = {
		environment: host.env,
		host: {
			binary: { value: host.binary, provenance: "bridge-observed" },
			binary_sha256: {
				value: sha256Hex(fs.readFileSync(host.binary)),
				provenance: "bridge-observed",
			},
			command: {
				value: [host.binary, ...host.args, "<script>"],
				provenance: "declared",
			},
			env_keys: {
				value: Object.keys(hostEnv(host.env, "/case")).sort(),
				provenance: "declared",
			},
		},
		subject: {
			id: { value: subject.manifest.id, provenance: "declared" },
			version: { value: subject.manifest.version, provenance: "declared" },
			entry: { value: subject.manifest.entry, provenance: "declared" },
			entry_sha256: {
				value: subject.entrySha256,
				provenance: "bridge-observed",
			},
		},
		controls: controls.results,
	};
	if (!controls.pass) {
		return {
			ok: false,
			facts,
			reason: "an environment control gave the wrong result",
		};
	}
	const probed = await runRuntimeProbe(host);
	if (probed.error) {
		return { ok: false, facts, reason: probed.error };
	}
	const runtime = probed.runtime;
	facts.host.runtime = { value: runtime, provenance: "host-reported" };

	const workDir = makeWorkDir();
	let probe;
	try {
		const nonce = prepareCase(
			workDir,
			subject,
			host,
			"describe",
			"",
			new Uint8Array(),
		);
		probe = await runHost(
			host,
			workDir,
			"shim.mjs",
			nonce,
			HANDSHAKE_RUN_DEADLINE_MS,
			1024 * 1024,
		);
	} finally {
		removeWorkDir(workDir);
	}
	facts.load_probe = {
		host: hostStatusFact(probe),
		provenance: "bridge-observed",
	};
	const failure = abnormal(probe);
	if (failure !== null) {
		return { ok: false, facts, reason: `load probe: ${failure}` };
	}
	if (probe.results.length !== 1 || probe.malformed !== 0) {
		return {
			ok: false,
			facts,
			reason: `load probe returned ${probe.results.length} result lines and ${probe.malformed} malformed lines`,
		};
	}
	const got = probe.results[0];
	if (got.phase === "describe" && got.ok === true) {
		const reported = got.describe || {};
		if (
			reported.id !== subject.manifest.id ||
			reported.version !== subject.manifest.version
		) {
			return {
				ok: false,
				facts,
				reason: `subject identity (id_hex ${hex(reported.id)}, version_hex ${hex(reported.version)}) differs from the declared ${subject.manifest.id}@${subject.manifest.version}`,
			};
		}
		facts.load = { outcome: "loaded", provenance: "bridge-observed" };
	} else if (got.phase === "load" || got.phase === "describe") {
		facts.load = {
			outcome: "failed",
			error_class_hex: hex(got.error_class || "unknown"),
			message_hex: hex(got.message || ""),
			provenance: "bridge-observed",
		};
	} else {
		return {
			ok: false,
			facts,
			reason: `unexpected load probe phase (${hex(JSON.stringify(got.phase))})`,
		};
	}
	const runtimeLabel = `${runtime.name} ${runtime.version}`;
	return {
		ok: true,
		facts,
		reply: {
			version: PROTOCOL_VERSION,
			subject: subject.manifest.id,
			subject_version: subject.manifest.version,
			language: "javascript",
			engine: `${subject.manifest.id} via js-host ${host.env} (${runtimeLabel})`,
			formats: subject.manifest.formats,
			operations: subject.manifest.operations,
		},
	};
}

// caseTimeouts returns the coordinator's timeout for the case (max_wall_ms,
// or its 5-second default) and the bridge's own host deadline, which is
// shortly before it. On the deadline the bridge kills the host group and then
// waits past the coordinator's timeout, so under containment the coordinator
// records timeout_exceeded with no host left running; run standalone, the
// bridge exits 124 after the wait.
export function caseTimeouts(request) {
	const wall =
		request.budgets && Number(request.budgets.max_wall_ms) > 0
			? Number(request.budgets.max_wall_ms)
			: 5000;
	const margin = Math.min(300, Math.floor(wall / 4));
	return { wall, hostDeadline: wall - margin, holdMs: margin + 2000 };
}

// runCase answers one CaseRequest. It returns the response object, or throws
// BridgeError for failures that must not be recorded as a subject answer.
export async function runCase(subject, host, request) {
	const base = {
		version: PROTOCOL_VERSION,
		case_id: request.case_id || "",
		subject: subject.manifest.id,
		subject_version: subject.manifest.version,
	};
	if (request.version !== PROTOCOL_VERSION) {
		throw new BridgeError(
			`request protocol ${JSON.stringify(request.version)}, want ${PROTOCOL_VERSION}`,
		);
	}
	if (!subject.manifest.operations.includes(request.operation)) {
		return {
			...base,
			status: "unsupported",
			error_code: "unsupported_operation",
		};
	}
	if (!subject.manifest.formats.includes(request.format)) {
		return { ...base, status: "unsupported", error_code: "unsupported_format" };
	}
	const input = Buffer.from(request.input_base64 || "", "base64");
	const timeouts = caseTimeouts(request);
	const workDir = makeWorkDir();
	let observed;
	try {
		const nonce = prepareCase(
			workDir,
			subject,
			host,
			"run",
			request.operation,
			input,
		);
		observed = await runHost(
			host,
			workDir,
			"shim.mjs",
			nonce,
			timeouts.hostDeadline,
		);
	} finally {
		removeWorkDir(workDir);
	}
	const failure = abnormal(observed);
	if (failure !== null) {
		const fact = hostStatusFact(observed);
		if (observed.timedOut) {
			throw new BridgeError(
				`host deadline exceeded; killed host group ${observed.pid}`,
				124,
				{ holdMs: timeouts.holdMs, failure: fact },
			);
		}
		// Only fatal signals are mirrored (by the driver); an exit code never
		// is, so a host cannot choose a code the coordinator reads as an
		// out-of-memory kill (137). The host's code is in the failure line.
		throw new BridgeError(`host terminated abnormally: ${failure}`, 3, {
			hostSignal: fact.signal,
			failure: fact,
		});
	}
	if (observed.results.length !== 1 || observed.malformed !== 0) {
		throw new BridgeError(
			`expected exactly one result line, got ${observed.results.length} (${observed.malformed} malformed; host stderr_hex ${hex(observed.stderr.trim().slice(0, 300))})`,
		);
	}
	const got = observed.results[0];
	if (got.phase === "load") {
		process.stderr.write(
			`js-host: subject failed to load (error_class_hex ${hex(got.error_class)}, message_hex ${hex(got.message)})\n`,
		);
		return {
			...base,
			status: "unsupported",
			error_code: "subject_load_failed",
		};
	}
	if (got.threw) {
		throw new BridgeError(
			`subject threw during ${request.operation} (error_class_hex ${hex(got.error_class)}, message_hex ${hex(got.message)})`,
		);
	}
	if (got.phase !== "run") {
		throw new BridgeError(
			`unexpected result phase (${hex(JSON.stringify(got.phase))})`,
		);
	}
	if (got.ok === true) {
		const bytes = Buffer.from(got.output_base64, "base64");
		const response = {
			...base,
			status: "ok",
			output_sha256: sha256Hex(bytes),
			output_bytes: bytes.length,
			document_count: 1,
		};
		// canonical_value only for small outputs that are valid UTF-8; the
		// digest and length are reported either way.
		if (bytes.length <= 4096) {
			try {
				response.canonical_value = new TextDecoder("utf-8", {
					fatal: true,
					ignoreBOM: true,
				}).decode(bytes);
			} catch {
				// not UTF-8: omit canonical_value
			}
		}
		return response;
	}
	if (got.missing_operation) {
		throw new BridgeError(
			`subject declares ${request.operation} but does not export it`,
		);
	}
	if (got.bad_result) {
		throw new BridgeError(
			`subject returned a malformed result for ${request.operation}`,
		);
	}
	const mapped = Object.hasOwn(subject.manifest.codes, got.code)
		? subject.manifest.codes[got.code]
		: null;
	if (mapped === null) {
		throw new BridgeError(
			`subject code (code_hex ${hex(got.code)}) has no mapping in subject.json`,
		);
	}
	return {
		...base,
		status: "error",
		error_phase: V0_PHASE[mapped.phase],
		error_code: mapped.kind,
	};
}
