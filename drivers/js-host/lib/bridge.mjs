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
} from "./controls.mjs";

export const PROTOCOL_VERSION = "docpresser-driver/v0";

const LIB_DIR = path.dirname(fileURLToPath(import.meta.url));
export const DRIVER_DIR = path.dirname(LIB_DIR);
const SHIM_PATH = path.join(LIB_DIR, "shim.mjs");

// Environments this build implements, and the ones it names but refuses.
export const ENVIRONMENTS = ["node", "deno", "bun"];
export const PLANNED_ENVIRONMENTS = [
	"browser-strict-csp",
	"browser-csp-wasm",
	"edge-isolate",
];

// Host command lines. The script path is appended. Deno runs with no
// permission flags, so file, network, environment and subprocess access are
// denied, and it never fetches or prompts.
const HOSTS = {
	node: { binary: "node", args: [] },
	deno: {
		binary: "deno",
		args: ["run", "--no-prompt", "--cached-only", "--no-config", "--no-lock"],
	},
	bun: { binary: "bun", args: ["--no-install"] },
};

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

export class BridgeError extends Error {
	constructor(message, exitCode = 3) {
		super(message);
		this.name = "BridgeError";
		this.exitCode = exitCode;
	}
}

function sha256Hex(data) {
	return crypto.createHash("sha256").update(data).digest("hex");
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
			!(mapped.phase in V0_PHASE) ||
			typeof mapped.kind !== "string"
		) {
			throw new BridgeError(
				`subject.json: code ${code} has no valid {phase, kind} mapping`,
				2,
			);
		}
	}
	const entryPath = path.join(dir, manifest.entry);
	if (path.dirname(path.resolve(entryPath)) !== path.resolve(dir)) {
		throw new BridgeError(
			"subject.json: entry must name a file in the subject directory",
			2,
		);
	}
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
	return { env, binary, args: spec.args };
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

// runHost runs one script under the host and collects its result lines.
// The host stays in the bridge's process group, so the coordinator's
// containment kill reaches it; the bridge's own deadline kills it directly.
export function runHost(
	host,
	workDir,
	script,
	nonce,
	deadlineMs,
	maxStdoutBytes = 256 * 1024 * 1024,
) {
	return new Promise((resolve) => {
		const child = spawn(host.binary, [...host.args, script], {
			cwd: workDir,
			env: hostEnv(host.env, workDir),
			stdio: ["ignore", "pipe", "pipe"],
		});
		const out = [];
		let outBytes = 0;
		let overflow = false;
		let err = "";
		let timedOut = false;
		const timer = setTimeout(() => {
			timedOut = true;
			child.kill("SIGKILL");
		}, deadlineMs);
		child.stdout.on("data", (chunk) => {
			outBytes += chunk.length;
			if (outBytes > maxStdoutBytes) {
				overflow = true;
				child.kill("SIGKILL");
				return;
			}
			out.push(chunk);
		});
		child.stderr.on("data", (chunk) => {
			if (err.length < 8192) {
				err += chunk.toString("utf8");
			}
		});
		const finish = (exitCode, signal, spawnError) => {
			clearTimeout(timer);
			const prefix = `JSHOST:${nonce}:`;
			const results = [];
			let malformed = 0;
			for (const line of Buffer.concat(out).toString("utf8").split("\n")) {
				if (!line.startsWith(prefix)) {
					continue;
				}
				try {
					results.push(JSON.parse(line.slice(prefix.length)));
				} catch {
					malformed++;
				}
			}
			resolve({
				exitCode,
				signal,
				timedOut,
				overflow,
				spawnError,
				pid: child.pid,
				results,
				malformed,
				stderr: err.slice(0, 8192),
			});
		};
		child.on("error", (e) => finish(null, null, e.message));
		child.on("close", (code, signal) => finish(code, signal, null));
	});
}

function newNonce() {
	return crypto.randomBytes(16).toString("hex");
}

// prepareCase writes the case directory: case.mjs, input.mjs, the shim and a
// copy of the subject directory.
function prepareCase(workDir, subject, mode, operation, input) {
	const nonce = newNonce();
	fs.writeFileSync(
		path.join(workDir, "case.mjs"),
		`export const nonce = ${JSON.stringify(nonce)};\nexport const mode = ${JSON.stringify(mode)};\nexport const operation = ${JSON.stringify(operation)};\n`,
	);
	fs.writeFileSync(
		path.join(workDir, "input.mjs"),
		`export const inputBase64 = ${JSON.stringify(Buffer.from(input).toString("base64"))};\n`,
	);
	fs.copyFileSync(SHIM_PATH, path.join(workDir, "shim.mjs"));
	fs.cpSync(subject.dir, path.join(workDir, "subject"), { recursive: true });
	return nonce;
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
				15000,
				1024 * 1024,
			);
			if (observed.spawnError) {
				results.push({
					id,
					expected,
					pass: false,
					reason: `host failed to start: ${observed.spawnError}`,
				});
				continue;
			}
			const verdict = evaluateControl(expected, observed);
			results.push({
				id,
				expected,
				observed:
					observed.results.length === 1
						? observed.results[0]
						: observed.results,
				exit_code: observed.exitCode,
				pass: verdict.pass,
				reason: verdict.reason,
			});
		} finally {
			removeWorkDir(workDir);
		}
	}
	return { results, pass: results.length > 0 && results.every((r) => r.pass) };
}

async function hostFile(binary) {
	return sha256Hex(fs.readFileSync(binary));
}

// handshake runs the controls and a load probe, and returns the handshake
// object plus the facts record written to stderr.
// controlSet overrides the expectations and sources (tests only).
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
				value: await hostFile(host.binary),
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

	const workDir = makeWorkDir();
	let probe;
	try {
		const nonce = prepareCase(
			workDir,
			subject,
			"describe",
			"",
			new Uint8Array(),
		);
		probe = await runHost(host, workDir, "shim.mjs", nonce, 15000, 1024 * 1024);
	} finally {
		removeWorkDir(workDir);
	}
	const got = probe.results.length === 1 ? probe.results[0] : null;
	if (got === null) {
		return {
			ok: false,
			facts,
			reason: `load probe returned ${probe.results.length} result lines (exit ${probe.exitCode})`,
		};
	}
	let runtime = { name: host.env, version: "" };
	if (got.phase === "describe" && got.ok === true) {
		runtime = got.runtime;
		if (runtime.name !== host.env) {
			return {
				ok: false,
				facts,
				reason: `host reports runtime ${runtime.name}, expected ${host.env}`,
			};
		}
		const reported = got.describe || {};
		if (
			reported.id !== subject.manifest.id ||
			reported.version !== subject.manifest.version
		) {
			return {
				ok: false,
				facts,
				reason: `subject reports ${reported.id}@${reported.version}, declared ${subject.manifest.id}@${subject.manifest.version}`,
			};
		}
		facts.host.runtime = { value: runtime, provenance: "host-reported" };
		facts.load = { outcome: "loaded", provenance: "bridge-observed" };
	} else {
		facts.load = {
			outcome: "failed",
			error_class: got.error_class || "unknown",
			message: got.message || "",
			provenance: "bridge-observed",
		};
	}
	const runtimeLabel = runtime.version
		? `${runtime.name} ${runtime.version}`
		: host.env;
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

function deadlineFor(request) {
	const wall =
		request.budgets && Number(request.budgets.max_wall_ms) > 0
			? Number(request.budgets.max_wall_ms)
			: 5000;
	// One second past the coordinator's own timeout, so under containment the
	// coordinator's kill (recorded as timeout_exceeded) always comes first.
	return wall + 1000;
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
	const workDir = makeWorkDir();
	let observed;
	try {
		const nonce = prepareCase(
			workDir,
			subject,
			"run",
			request.operation,
			input,
		);
		observed = await runHost(
			host,
			workDir,
			"shim.mjs",
			nonce,
			deadlineFor(request),
		);
	} finally {
		removeWorkDir(workDir);
	}
	if (observed.timedOut) {
		throw new BridgeError(
			`host deadline exceeded; killed host pid ${observed.pid}`,
			124,
		);
	}
	if (observed.spawnError) {
		throw new BridgeError(`host failed to start: ${observed.spawnError}`);
	}
	if (observed.overflow) {
		throw new BridgeError("host output exceeded the bridge cap");
	}
	if (observed.results.length !== 1 || observed.malformed !== 0) {
		throw new BridgeError(
			`expected exactly one result line, got ${observed.results.length} (${observed.malformed} malformed; host exit ${observed.exitCode}, signal ${observed.signal}): ${observed.stderr.trim().slice(0, 300)}`,
		);
	}
	const got = observed.results[0];
	if (got.phase === "load") {
		process.stderr.write(
			`js-host: subject failed to load: ${got.error_class}: ${got.message}\n`,
		);
		return {
			...base,
			status: "unsupported",
			error_code: "subject_load_failed",
		};
	}
	if (got.threw) {
		throw new BridgeError(
			`subject threw ${got.error_class} during ${request.operation}: ${got.message}`,
		);
	}
	if (got.phase !== "run") {
		throw new BridgeError(
			`unexpected result phase ${JSON.stringify(got.phase)}`,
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
		if (bytes.length > 0 && bytes.length <= 4096) {
			const text = new TextDecoder("utf-8", {
				fatal: true,
				ignoreBOM: true,
			}).decode(bytes);
			response.canonical_value = text;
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
			`subject code ${JSON.stringify(got.code)} has no mapping in subject.json`,
		);
	}
	return {
		...base,
		status: "error",
		error_phase: V0_PHASE[mapped.phase],
		error_code: mapped.kind,
	};
}
