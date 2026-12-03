// js-host bridge: runs a pure ES-module subject under a selected JavaScript
// runtime environment and answers docpresser-driver/v0.
import { spawn, spawnSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

import {
	CONTROL_EXPECTATIONS,
	CONTROL_SOURCES,
	evaluateControl,
	RUNTIME_PROBE_SOURCE,
} from "./controls.mjs";
import {
	BROWSER_FLAGS,
	CSP_HEADERS,
	Cdp,
	cspViolation,
	startSiteServer,
	writePage,
} from "./browser.mjs";
import {
	loadPackage,
	makeTreeWritable,
	PackageError,
	writePackage,
} from "./package.mjs";
import { hex, writeMessage } from "./stderr.mjs";
import {
	CASE_INDEX,
	CONTROL_INDEX,
	WORKERD_COMPATIBILITY_DATE,
	WORKERD_COMPATIBILITY_FLAGS,
	writeWorkerdConfig,
} from "./workerd.mjs";

export { hex };

export const PROTOCOL_VERSION = "docpresser-driver/v0";

const LIB_DIR = path.dirname(fileURLToPath(import.meta.url));
export const DRIVER_DIR = path.dirname(LIB_DIR);
const SHIM_PATH = path.join(LIB_DIR, "shim.mjs");
const SUPERVISOR_PATH = path.join(LIB_DIR, "supervisor.mjs");

// Environments this build implements, and the ones it names but refuses.
export const ENVIRONMENTS = [
	"node",
	"deno",
	"bun",
	"browser-strict-csp",
	"browser-csp-wasm",
	"edge-isolate",
];
export const PLANNED_ENVIRONMENTS = [];
const BROWSER_ENVIRONMENTS = new Set([
	"browser-strict-csp",
	"browser-csp-wasm",
]);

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

// A handshake runs four controls and a load probe (plus a runtime probe
// outside the browser), one after another, and must finish inside the
// coordinator's 10-second handshake timeout. They share one budget: each run
// may use whatever is left of it.
const HANDSHAKE_BUDGET_MS = 9000;
// After a page reports its result, the browser stays open this long so that
// policy-violation reports queued behind the result still arrive.
export const BROWSER_SETTLE_MS = 250;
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
		// Values behind the message. The message itself is a driver-authored
		// constant; stderr.mjs encodes the detail.
		this.detail = extra.detail || null;
	}
}

function sha256Hex(data) {
	return crypto.createHash("sha256").update(data).digest("hex");
}

// Hashes a file in fixed-size chunks. A host binary can be larger than the
// memory containment allows the driver during the handshake (the official
// Linux node binary is about 120 MB), so it is never read whole.
function sha256File(file) {
	const hash = crypto.createHash("sha256");
	const fd = fs.openSync(file, "r");
	try {
		const chunk = Buffer.allocUnsafe(1 << 20);
		let n;
		while ((n = fs.readSync(fd, chunk, 0, chunk.length, null)) > 0) {
			hash.update(chunk.subarray(0, n));
		}
	} finally {
		fs.closeSync(fd);
	}
	return hash.digest("hex");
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
// A subject that names a package archive needs options.packages, the
// absolute directory the archive is read from; the archive must match the
// digest in subject.json and is checked here, before any host runs.
export function loadSubject(arg, options = {}) {
	let dir;
	if (/^[a-z0-9][a-z0-9-]*$/.test(arg)) {
		dir = path.join(DRIVER_DIR, "subjects", arg);
	} else if (path.isAbsolute(arg)) {
		dir = arg;
	} else {
		throw new BridgeError(
			"--subject must be a bundled subject name or an absolute path",
			2,
			{ detail: { subject: arg } },
		);
	}
	const manifestPath = path.join(dir, "subject.json");
	let manifest;
	try {
		manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
	} catch (err) {
		throw new BridgeError("cannot read subject.json", 2, {
			detail: { path: manifestPath, error: err.message },
		});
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
				"subject.json: a code has no valid {phase, kind} mapping",
				2,
				{ detail: { code } },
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
	// profiles: the request profiles the subject accepts, either one list
	// for every operation or a list per declared operation.
	if (manifest.profiles !== undefined) {
		const isList = (v) =>
			Array.isArray(v) && v.every((p) => typeof p === "string" && p !== "");
		const valid = Array.isArray(manifest.profiles)
			? isList(manifest.profiles)
			: manifest.profiles !== null &&
				typeof manifest.profiles === "object" &&
				Object.entries(manifest.profiles).every(
					([op, list]) => manifest.operations.includes(op) && isList(list),
				);
		if (!valid) {
			throw new BridgeError(
				"subject.json: profiles must be a list of non-empty strings, or such a list per declared operation",
				2,
			);
		}
	}
	const pkg =
		manifest.package === undefined
			? null
			: loadSubjectPackage(dir, manifest.package, options.packages);
	const entryPath = path.join(dir, manifest.entry);
	let entryBytes;
	try {
		entryBytes = fs.readFileSync(entryPath);
	} catch (err) {
		throw new BridgeError("cannot read the subject entry", 2, {
			detail: { path: entryPath, error: err.message },
		});
	}
	return {
		dir,
		manifest,
		entryPath,
		entrySha256: sha256Hex(entryBytes),
		package: pkg,
	};
}

// loadSubjectPackage checks a subject.json package declaration and loads the
// archive it names from packagesDir.
function loadSubjectPackage(dir, declared, packagesDir) {
	if (
		declared === null ||
		typeof declared !== "object" ||
		typeof declared.file !== "string" ||
		!/^[A-Za-z0-9][A-Za-z0-9._+-]*\.tgz$/.test(declared.file) ||
		typeof declared.sha256 !== "string" ||
		!/^[0-9a-f]{64}$/.test(declared.sha256) ||
		(declared.source !== undefined &&
			(declared.source === null ||
				typeof declared.source !== "object" ||
				Array.isArray(declared.source) ||
				!Object.values(declared.source).every((v) => typeof v === "string")))
	) {
		throw new BridgeError(
			"subject.json: package must give a .tgz file name, its sha256 and optional string source fields",
			2,
		);
	}
	if (typeof packagesDir !== "string" || !path.isAbsolute(packagesDir)) {
		throw new BridgeError(
			"the subject names a package archive: --packages must give an absolute directory",
			2,
			{ detail: { package: declared.file } },
		);
	}
	// The archive is extracted to subject/package in each case directory.
	if (fs.existsSync(path.join(dir, "package"))) {
		throw new BridgeError(
			"the subject directory has its own package entry; the archive is extracted there",
			2,
		);
	}
	let loaded;
	try {
		loaded = loadPackage(
			path.join(packagesDir, declared.file),
			declared.sha256,
		);
	} catch (err) {
		if (err instanceof PackageError) {
			throw new BridgeError(err.message, 2, {
				detail: { package: declared.file, ...err.detail },
			});
		}
		throw err;
	}
	return {
		file: declared.file,
		sha256: loaded.sha256,
		source: declared.source ?? null,
		entries: loaded.entries,
		fileCount: loaded.fileCount,
	};
}

// resolveHost returns the host for an environment. A browser environment
// takes the browser binary only from options.browser (the driver's --browser
// argument): an absolute path to a pinned chrome-headless-shell, never PATH
// or an installed browser.
export function resolveHost(env, options = {}) {
	if (PLANNED_ENVIRONMENTS.includes(env)) {
		throw new BridgeError(
			"the environment is not implemented in this build",
			2,
			{ detail: { environment: env } },
		);
	}
	if (!ENVIRONMENTS.includes(env)) {
		throw new BridgeError(
			`unknown environment (want one of ${ENVIRONMENTS.join(", ")})`,
			2,
			{ detail: { environment: env } },
		);
	}
	if (env === "edge-isolate") {
		const workerd = options.workerd;
		if (typeof workerd !== "string" || !path.isAbsolute(workerd)) {
			throw new BridgeError(
				"edge-isolate needs --workerd with an absolute path to workerd",
				2,
			);
		}
		let binary;
		try {
			binary = fs.realpathSync(workerd);
			fs.accessSync(binary, fs.constants.X_OK);
			if (!fs.statSync(binary).isFile()) {
				throw new Error("not a file");
			}
		} catch (err) {
			throw new BridgeError("the --workerd path is not an executable file", 2, {
				detail: { path: workerd, error: err.message },
			});
		}
		return {
			env,
			kind: "workerd",
			binary,
			args: ["serve"],
			transport: "transport-workerd.mjs",
			compatibilityDate: WORKERD_COMPATIBILITY_DATE,
			compatibilityFlags: WORKERD_COMPATIBILITY_FLAGS,
		};
	}
	if (BROWSER_ENVIRONMENTS.has(env)) {
		const browser = options.browser;
		if (typeof browser !== "string" || !path.isAbsolute(browser)) {
			throw new BridgeError(
				"browser environments need --browser with an absolute path to chrome-headless-shell",
				2,
			);
		}
		let binary;
		try {
			binary = fs.realpathSync(browser);
			fs.accessSync(binary, fs.constants.X_OK);
			if (!fs.statSync(binary).isFile()) {
				throw new Error("not a file");
			}
		} catch (err) {
			throw new BridgeError("the --browser path is not an executable file", 2, {
				detail: { path: browser, error: err.message },
			});
		}
		return {
			env,
			kind: "browser",
			binary,
			args: BROWSER_FLAGS,
			csp: CSP_HEADERS[env],
			transport: "transport-browser.mjs",
		};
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
		return;
	} catch {
		// an extracted package is read-only: make it writable and retry
	}
	try {
		makeTreeWritable(dir);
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
				argv: [host.binary, ...host.args, script],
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

// runBrowser runs pages in one fresh browser, inside a supervisor that leads
// its own process group (see supervisor.mjs), with the browser's
// --remote-debugging-pipe relayed through the supervisor. Each page's files
// are already under workDir/site/<page.path>; the profile goes to
// workDir/profile. The bridge serves the site on 127.0.0.1 with the
// environment's exact Content-Security-Policy header. For each page in turn it
// opens a new browser context, adds the __jsHost binding, navigates, and reads
// that page's result line from the binding (page session only) and policy
// violations from the browser's own issue reports, never from stdout.
//
// Attribution. A case or load probe (one page, mode "run") has the browser to
// itself, so every target that appears in it is attached as it starts (pages,
// iframes, dedicated, shared and service workers, worklets), held until its
// reporting is enabled, and every policy violation, uncaught exception and
// crash from any of them counts for the run. Service workers are refused: a
// service worker target is never resumed, so its code never runs, and it is
// recorded as a violation. The controls (mode "controls") share one browser;
// each control's events count for that control, and controls start no other
// targets, so any other target that appears fails every control.
//
// Timing: every page must report its result before the result deadline, which
// is the run's deadline minus the settle window, so an accepted result always
// keeps its full window. A target that starts during the window extends it
// until a full window has passed since it was resumed (within the run's
// deadline: if the run's deadline arrives first, the window closes there and
// the page is judged on what was recorded so far). After a page's window,
// nothing more is recorded for it. A page that has reported is never timed
// out; only pages that had not reported when their result deadline passed
// are. When the last page
// has settled, the bridge ends the browser itself; a settled page is judged on
// what happened in its own window.
export async function runBrowser(
	host,
	workDir,
	pages,
	deadlineMs,
	mode = "run",
) {
	const siteDir = path.join(workDir, "site");
	const profileDir = path.join(workDir, "profile");
	fs.mkdirSync(profileDir);
	const server = await startSiteServer(siteDir, host.csp);
	const startedAt = Date.now();
	const resultDeadlineAt = startedAt + deadlineMs - BROWSER_SETTLE_MS;
	const attributeAll = mode === "run";
	try {
		return await new Promise((resolve) => {
			const supervisor = spawn(
				process.execPath,
				[SUPERVISOR_PATH, "--bridge-pid", String(process.pid)],
				{
					cwd: workDir,
					env: {},
					detached: true,
					stdio: ["pipe", "pipe", "pipe", "pipe", "pipe", "pipe"],
				},
			);
			const pgid = supervisor.pid;
			if (pgid !== undefined) {
				liveGroups.add(pgid);
			}
			let err = "";
			let statusText = "";
			let finished = false;
			let graceTimer = null;
			let protocolError = null;
			let browserVersion = null;
			// Targets present before the first page (the browser's own blank
			// page); they run no code and are not counted.
			const baseline = new Set();
			// Targets other than the pages, in controls mode (unexpected).
			const extraTargets = [];
			const seenTargets = new Set();
			let pendingSetups = 0;
			let lastResumedAt = 0;
			const argv = [
				host.binary,
				...host.args,
				`--user-data-dir=${profileDir}`,
				"about:blank",
			];
			const state = pages.map((page) => ({
				page,
				browserContextId: null,
				targetId: null,
				sessionId: null,
				children: new Set(),
				results: [],
				violations: [],
				malformed: 0,
				exceptions: 0,
				crashed: false,
				// The page's result (or crash) has arrived.
				hasResult: false,
				done: false,
				timedOut: false,
				reported: null,
			}));

			const finish = () => {
				if (finished) {
					return;
				}
				finished = true;
				clearTimeout(overall);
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
				const requests = [...server.requests];
				resolve(
					state.map((s) => {
						const prefix = s.page.path ? `/${s.page.path}/` : "/";
						return {
							status,
							timedOut: s.timedOut,
							// A page that neither finished nor timed out: the
							// browser exited or the protocol failed first.
							incomplete: !s.done && !s.timedOut,
							// The page reported and its settle window ended: it is
							// judged on what happened in that window, not on how
							// the browser ended afterwards.
							settled: s.done,
							extraTargets: [...extraTargets],
							argv,
							overflow: false,
							spawnError: status?.spawn_error || null,
							pid: pgid,
							results: s.results,
							malformed: s.malformed,
							violations: s.violations,
							exceptions: s.exceptions,
							crashed: s.crashed,
							protocolError,
							browser: browserVersion,
							requests: requests
								.filter((r) => r.startsWith(prefix))
								.map((r) => `/${r.slice(prefix.length)}`),
							stderr: err.slice(0, 8192),
						};
					}),
				);
			};
			// abort kills the browser's group and finishes once its pipes close
			// (or after the close grace).
			const abort = () => {
				if (pgid !== undefined) {
					killGroup(pgid);
				}
				if (graceTimer === null) {
					graceTimer = setTimeout(finish, CLOSE_GRACE_MS);
				}
			};
			// At a deadline, a page that has already reported is never timed out:
			// its settle window closes there and it is judged on what was
			// recorded so far. Only pages without a result time out.
			const timeOutUnfinished = () => {
				for (const s of state) {
					if (!s.done) {
						if (s.hasResult) {
							s.done = true;
						} else {
							s.timedOut = true;
						}
					}
				}
			};
			// The run's own deadline guards everything, including a browser that
			// never answers the protocol.
			const overall = setTimeout(() => {
				timeOutUnfinished();
				if (state.every((s) => s.done)) {
					finish();
				} else {
					abort();
				}
			}, deadlineMs);

			supervisor.stdout.on("data", () => {});
			supervisor.stderr.on("data", (chunk) => {
				if (err.length < 8192) {
					err += chunk.toString("utf8");
				}
			});
			supervisor.stdio[3].on("data", (chunk) => {
				statusText += chunk.toString("utf8");
			});
			supervisor.stdin.on("error", () => {});
			supervisor.on("error", () => finish());
			supervisor.on("close", () => finish());
			supervisor.stdin.write(
				`${JSON.stringify({
					binary: host.binary,
					args: argv.slice(1),
					cwd: workDir,
					env: hostEnv(host.env, workDir),
					relay: true,
					hostStdin: "",
				})}\n`,
			);

			const cdp = new Cdp(supervisor.stdio[4], supervisor.stdio[5]);
			const autoAttach = (sessionId) =>
				cdp.send(
					"Target.setAutoAttach",
					{ autoAttach: true, waitForDebuggerOnStart: true, flatten: true },
					sessionId,
				);
			// The page (or control) a session's events count for.
			const owner = (sessionId) => {
				if (attributeAll) {
					return state[0];
				}
				return state.find(
					(x) =>
						sessionId !== undefined &&
						(x.sessionId === sessionId || x.children.has(sessionId)),
				);
			};
			// adopt enables reporting on a newly attached target and then lets it
			// run. The settle window waits for adoptions in progress.
			const adopt = async (s, sessionId) => {
				pendingSetups++;
				s.children.add(sessionId);
				try {
					await cdp.send("Runtime.enable", {}, sessionId).catch(() => {});
					await cdp.send("Audits.enable", {}, sessionId).catch(() => {});
					await cdp.send("Inspector.enable", {}, sessionId).catch(() => {});
					await autoAttach(sessionId).catch(() => {});
					await cdp
						.send("Runtime.runIfWaitingForDebugger", {}, sessionId)
						.catch(() => {});
					lastResumedAt = Date.now();
				} finally {
					pendingSetups--;
				}
			};
			const onAttached = (event) => {
				const info = event.params?.targetInfo || {};
				const sessionId = event.params?.sessionId;
				// One of the pages: known by its id, or (before createTarget has
				// answered) as the page in a browser context the bridge created.
				const ours = state.some(
					(s) =>
						s.targetId === info.targetId ||
						(info.type === "page" &&
							s.targetId === null &&
							s.browserContextId !== null &&
							s.browserContextId === info.browserContextId),
				);
				if (!sessionId || ours) {
					// One of the pages, attached explicitly; nothing to adopt.
					if (sessionId && event.params?.waitingForDebugger) {
						cdp
							.send("Runtime.runIfWaitingForDebugger", {}, sessionId)
							.catch(() => {});
					}
					return;
				}
				if (baseline.has(info.targetId)) {
					cdp
						.send("Runtime.runIfWaitingForDebugger", {}, sessionId)
						.catch(() => {});
					return;
				}
				const first = !seenTargets.has(info.targetId);
				seenTargets.add(info.targetId);
				if (!attributeAll) {
					// Controls start no other targets; leave it held, and fail.
					if (first) {
						extraTargets.push(String(info.type));
					}
					return;
				}
				const s = state[0];
				if (s.done) {
					return;
				}
				if (info.type === "service_worker") {
					// Refused: never resumed, recorded once.
					if (first) {
						s.violations.push({
							directive: "",
							type: "ServiceWorkerRefused",
							blocked: String(info.url ?? ""),
							disposition: "enforce",
						});
					}
					return;
				}
				adopt(s, sessionId);
			};
			cdp.onEvent((event) => {
				if (event.method === "Target.attachedToTarget") {
					onAttached(event);
					return;
				}
				const s = owner(event.sessionId);
				// Nothing is recorded for a page after its settle window.
				if (!s || s.done || event.sessionId === undefined) {
					return;
				}
				if (event.method === "Runtime.bindingCalled") {
					if (event.sessionId !== s.sessionId) {
						return;
					}
					const resultPrefix = `JSHOST:${s.page.nonce}:`;
					const payload = String(event.params?.payload ?? "");
					if (payload.startsWith(resultPrefix)) {
						try {
							s.results.push(JSON.parse(payload.slice(resultPrefix.length)));
						} catch {
							s.malformed++;
						}
						s.hasResult = true;
						s.reported?.();
					}
				} else if (event.method === "Audits.issueAdded") {
					// Policy violations as the browser itself reports them.
					const violation = cspViolation(event.params?.issue);
					if (violation !== null) {
						s.violations.push(violation);
					}
				} else if (event.method === "Runtime.exceptionThrown") {
					s.exceptions++;
				} else if (event.method === "Inspector.targetCrashed") {
					s.crashed = true;
					s.hasResult = true;
					s.reported?.();
				}
			});
			// settle waits out the window after a result, extended until a full
			// window has passed since the last target was resumed and no target
			// setup is in progress.
			const settle = async () => {
				let until = Date.now() + BROWSER_SETTLE_MS;
				while (!finished) {
					until = Math.max(until, lastResumedAt + BROWSER_SETTLE_MS);
					if (Date.now() >= until && pendingSetups === 0) {
						return;
					}
					await new Promise((r) => setTimeout(r, 20));
				}
			};
			(async () => {
				browserVersion = await cdp.send("Browser.getVersion");
				const { targetInfos } = await cdp.send("Target.getTargets");
				for (const info of targetInfos || []) {
					baseline.add(info.targetId);
				}
				for (const [index, s] of state.entries()) {
					const gotResult = new Promise((r) => {
						s.reported = r;
					});
					const { browserContextId } = await cdp.send(
						"Target.createBrowserContext",
						{ disposeOnDetach: true },
					);
					s.browserContextId = browserContextId;
					const { targetId } = await cdp.send("Target.createTarget", {
						url: "about:blank",
						browserContextId,
					});
					s.targetId = targetId;
					const { sessionId } = await cdp.send("Target.attachToTarget", {
						targetId,
						flatten: true,
					});
					s.sessionId = sessionId;
					await cdp.send("Runtime.addBinding", { name: "__jsHost" }, sessionId);
					await cdp.send("Runtime.enable", {}, sessionId);
					await cdp.send("Inspector.enable", {}, sessionId);
					await cdp.send("Audits.enable", {}, sessionId);
					await autoAttach(sessionId);
					if (index === 0) {
						// Every target that appears in the browser from now on.
						await autoAttach(undefined);
					}
					const base = s.page.path ? `/${s.page.path}` : "";
					await cdp.send(
						"Page.navigate",
						{ url: `http://127.0.0.1:${server.port}${base}/index.html` },
						sessionId,
					);
					let resultTimer;
					const inTime = await Promise.race([
						gotResult.then(() => true),
						new Promise((r) => {
							resultTimer = setTimeout(
								() => r(false),
								Math.max(0, resultDeadlineAt - Date.now()),
							);
						}),
					]);
					clearTimeout(resultTimer);
					if (!inTime) {
						timeOutUnfinished();
						if (state.every((x) => x.done)) {
							finish();
						} else {
							abort();
						}
						return;
					}
					await settle();
					if (finished) {
						return;
					}
					s.done = true;
					// Close the page without waiting; the browser ends with the run.
					cdp.send("Target.closeTarget", { targetId }).catch(() => {});
				}
				finish();
			})().catch((e) => {
				if (!finished && graceTimer === null) {
					protocolError = e.message;
					abort();
				}
			});
		});
	} finally {
		await server.close();
	}
}

// runWorkerd runs one worker in a fresh workerd, inside a supervisor that
// leads its own process group (see supervisor.mjs). The worker's files are in
// workDir/site, with main as its main module; the bridge writes the workerd
// configuration (compatibility date and flags fixed, no nodejs_compat), starts
// workerd listening on a unix socket in workDir, sends one request carrying the
// run's nonce, and reads the result line from the response body. Once the
// response has arrived the run is settled and the bridge ends workerd; a
// settled run is judged on its response, not on how workerd ended afterwards.
// A response that completes only after the deadline (during the close grace)
// is late: the run is timed out, never settled.
// The result has runHost's shape, plus the HTTP status and the configuration's
// digest.
export function runWorkerd(
	host,
	workDir,
	main,
	nonce,
	deadlineMs,
	maxBodyBytes = 256 * 1024 * 1024,
) {
	maxBodyBytes ??= 256 * 1024 * 1024;
	const socketPath = path.join(workDir, "w.sock");
	let config;
	try {
		config = writeWorkerdConfig(
			workDir,
			path.join(workDir, "site"),
			main,
			socketPath,
		);
	} catch (err) {
		throw new BridgeError("the case cannot be packaged for workerd", 3, {
			detail: { error: err.message },
		});
	}
	const argv = [host.binary, ...host.args, config.configPath];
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
		let err = "";
		let statusText = "";
		let finished = false;
		let timedOut = false;
		let settled = false;
		let overflow = false;
		let httpStatus;
		let body = "";
		let graceTimer = null;
		let poll = null;

		const finish = () => {
			if (finished) {
				return;
			}
			finished = true;
			clearTimeout(deadline);
			clearTimeout(graceTimer);
			clearTimeout(poll);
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
			for (const l of body.split("\n")) {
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
				incomplete: !settled && !timedOut,
				settled,
				overflow,
				httpStatus,
				configSha256: config.sha256,
				spawnError: status?.spawn_error || null,
				argv,
				pid: pgid,
				results,
				malformed,
				stderr: err.slice(0, 8192),
			});
		};
		const abort = () => {
			if (pgid !== undefined) {
				killGroup(pgid);
			}
			if (graceTimer === null) {
				graceTimer = setTimeout(finish, CLOSE_GRACE_MS);
			}
		};
		const deadline = setTimeout(() => {
			if (!settled) {
				timedOut = true;
			}
			abort();
		}, deadlineMs);

		supervisor.stdout.on("data", () => {});
		supervisor.stderr.on("data", (chunk) => {
			if (err.length < 8192) {
				err += chunk.toString("utf8");
			}
		});
		supervisor.stdio[3].on("data", (chunk) => {
			statusText += chunk.toString("utf8");
		});
		supervisor.stdin.on("error", () => {});
		supervisor.on("error", () => finish());
		supervisor.on("close", () => finish());
		supervisor.stdin.write(
			`${JSON.stringify({
				binary: host.binary,
				args: argv.slice(1),
				cwd: workDir,
				env: hostEnv(host.env, workDir),
				hostStdin: "",
			})}\n`,
		);

		const request = () => {
			const req = http.request(
				{
					socketPath,
					path: "/",
					method: "GET",
					headers: { "x-js-host-nonce": nonce },
				},
				(res) => {
					httpStatus = res.statusCode;
					let bytes = 0;
					res.on("data", (chunk) => {
						bytes += chunk.length;
						if (bytes > maxBodyBytes) {
							overflow = true;
							abort();
							return;
						}
						body += chunk.toString("utf8");
					});
					res.on("end", () => {
						// A response that completes only after the deadline is
						// late: the run stays timed out and is not settled.
						if (!overflow && !finished && !timedOut) {
							settled = true;
							finish();
						}
					});
					res.on("error", () => {});
				},
			);
			req.on("error", (err) => {
				// The socket file exists once workerd binds it, which can be
				// before it listens: a refused connection is retried until
				// the deadline. Any other error means workerd went away
				// before answering, and the run is incomplete.
				if (
					!finished &&
					httpStatus === undefined &&
					!timedOut &&
					(err.code === "ECONNREFUSED" || err.code === "ENOENT")
				) {
					poll = setTimeout(request, 10);
				}
			});
			req.end();
		};
		// Wait for workerd's socket, then send the one request.
		const waitForSocket = () => {
			if (finished) {
				return;
			}
			if (fs.existsSync(socketPath)) {
				request();
				return;
			}
			poll = setTimeout(waitForSocket, 10);
		};
		waitForSocket();
	});
}

// runIn runs one script (already written to the case directory) under the
// host: a browser page, or a process for the other hosts.
function runIn(host, workDir, script, nonce, deadlineMs, maxStdoutBytes) {
	if (host.kind === "browser") {
		return runBrowser(host, workDir, [{ path: "", nonce }], deadlineMs).then(
			(observed) => observed[0],
		);
	}
	if (host.kind === "workerd") {
		return runWorkerd(
			host,
			workDir,
			"index.mjs",
			nonce,
			deadlineMs,
			maxStdoutBytes,
		);
	}
	return runHost(host, workDir, script, nonce, deadlineMs, maxStdoutBytes);
}

// remaining returns the time left before budgetEnd (at least a token amount,
// so an exhausted budget still yields a deadline rather than none).
function remaining(budgetEnd) {
	return Math.max(50, budgetEnd - Date.now());
}

// abnormal describes a host that did not exit normally as a constant reason
// plus detail, or returns null.
export function abnormal(observed) {
	// The most specific reason first: the deadline, then failures the driver
	// observed directly, then the host's exit status.
	if (observed.timedOut) {
		return { reason: "deadline exceeded" };
	}
	if (observed.overflow) {
		return { reason: "output exceeded the bridge cap" };
	}
	if (observed.spawnError) {
		return {
			reason: "host failed to start",
			detail: { error: observed.spawnError },
		};
	}
	if (observed.incomplete) {
		return { reason: "the host ended before the run finished" };
	}
	if (observed.crashed) {
		return { reason: "the page crashed" };
	}
	if (observed.exceptions > 0) {
		return {
			reason: "uncaught exception in the page",
			detail: { exceptions: observed.exceptions },
		};
	}
	if (observed.protocolError) {
		return {
			reason: "browser protocol failure",
			detail: { error: observed.protocolError },
		};
	}
	if (observed.httpStatus !== undefined && observed.httpStatus !== 200) {
		return {
			reason: "the isolate answered with an error status",
			detail: { http_status: observed.httpStatus },
		};
	}
	// A settled browser page is judged on its own window; the browser's end
	// afterwards (the bridge ends it) does not count.
	if (observed.settled) {
		return null;
	}
	if (observed.status === null) {
		return { reason: "no exit status from the host supervisor" };
	}
	if (observed.status.signal) {
		return {
			reason: "host killed by a signal",
			detail: { signal: observed.status.signal },
		};
	}
	if (observed.status.exit_code !== 0) {
		return {
			reason: "host exited non-zero",
			detail: { exit_code: observed.status.exit_code },
		};
	}
	return null;
}

function newNonce() {
	return crypto.randomBytes(16).toString("hex");
}

// prepareCase writes the case directory: case.mjs, input.mjs, the shim, the
// host's transport, a copy of the subject directory and, for a subject with a
// package, the archive's files (as loadSubject read them) in
// subject/package. It checks that the copied entry is the one loadSubject
// hashed.
function prepareCase(
	workDir,
	subject,
	host,
	mode,
	operation,
	input,
	profile = "",
) {
	const nonce = newNonce();
	// A browser page is served from workDir/site; other hosts run in workDir.
	if (host.kind === "browser") {
		workDir = path.join(workDir, "site");
		fs.mkdirSync(workDir);
		writePage(workDir, "shim.mjs", nonce);
	} else if (host.kind === "workerd") {
		// The worker's modules: its main module, then the same files as for
		// the other hosts.
		workDir = path.join(workDir, "site");
		fs.mkdirSync(workDir);
		fs.writeFileSync(path.join(workDir, "index.mjs"), CASE_INDEX);
	}
	const entry = `./subject/${subject.manifest.entry}`;
	fs.writeFileSync(
		path.join(workDir, "case.mjs"),
		// A literal import specifier: Deno admits statically known local
		// modules without read permission.
		`export const entry = ${JSON.stringify(entry)};\nexport const loadEntry = () => import(${JSON.stringify(entry)});\nexport const mode = ${JSON.stringify(mode)};\nexport const operation = ${JSON.stringify(operation)};\nexport const profile = ${JSON.stringify(profile)};\n`,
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
	if (subject.package) {
		writePackage(
			subject.package.entries,
			path.join(workDir, "subject", "package"),
		);
	}
	const copied = sha256Hex(
		fs.readFileSync(path.join(workDir, "subject", subject.manifest.entry)),
	);
	if (copied !== subject.entrySha256) {
		throw new BridgeError("the subject entry changed while it was copied");
	}
	return nonce;
}

function hostStatusFact(observed) {
	return {
		// The command this run actually started.
		argv: observed.argv || [],
		exit_code: observed.status ? observed.status.exit_code : null,
		signal: observed.status ? observed.status.signal : null,
		timed_out: observed.timedOut,
		stderr_tail: observed.stderr.slice(-500),
	};
}

// runControls runs every control expected for the environment. It returns the
// per-control results and whether all of them passed.
export async function runControls(
	host,
	expectations,
	sources,
	budgetEnd = Date.now() + HANDSHAKE_BUDGET_MS,
) {
	expectations = expectations || CONTROL_EXPECTATIONS[host.env];
	sources = sources || CONTROL_SOURCES;
	const results = [];
	// For a browser, the runtime facts come from the controls' browser, which
	// runs only control code.
	let runtime = null;
	if (host.kind === "browser") {
		return runBrowserControls(host, expectations, sources, budgetEnd);
	}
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
			let dir = workDir;
			if (host.kind === "workerd") {
				dir = path.join(workDir, "site");
				fs.mkdirSync(dir);
				fs.writeFileSync(path.join(dir, "index.mjs"), CONTROL_INDEX);
			}
			fs.writeFileSync(
				path.join(dir, "control.mjs"),
				source.replaceAll("__NONCE__", nonce),
			);
			const observed = await runIn(
				host,
				workDir,
				"control.mjs",
				nonce,
				remaining(budgetEnd),
				1024 * 1024,
			);

			const verdict = evaluateControl(expected, observed);
			results.push({
				id,
				expected,
				observed: JSON.stringify(
					observed.results.length === 1
						? observed.results[0]
						: observed.results,
				),
				host: hostStatusFact(observed),
				violations: observed.violations,
				pass: verdict.pass,
				reason: verdict.reason,
			});
		} finally {
			removeWorkDir(workDir);
		}
	}
	return {
		results,
		runtime,
		pass: results.length > 0 && results.every((r) => r.pass),
	};
}

// runBrowserControls runs every browser control as its own page, each in a
// separate browser context, in one browser that never loads subject code.
async function runBrowserControls(host, expectations, sources, budgetEnd) {
	const workDir = makeWorkDir();
	try {
		const site = path.join(workDir, "site");
		fs.mkdirSync(site);
		const entries = Object.entries(expectations);
		const pages = [];
		const missing = new Set();
		entries.forEach(([id], index) => {
			const nonce = newNonce();
			const source = sources[id];
			if (typeof source !== "string") {
				missing.add(id);
			}
			const dir = path.join(site, `c${index}`);
			fs.mkdirSync(dir);
			writePage(dir, "control.mjs", nonce);
			fs.writeFileSync(
				path.join(dir, "control.mjs"),
				(source || "").replaceAll("__NONCE__", nonce),
			);
			pages.push({ path: `c${index}`, nonce });
		});
		const observed = await runBrowser(
			host,
			workDir,
			pages,
			remaining(budgetEnd),
			"controls",
		);
		const results = entries.map(([id, expected], index) => {
			if (missing.has(id)) {
				return { id, expected, pass: false, reason: "no control source" };
			}
			const o = observed[index];
			const verdict = evaluateControl(expected, o);
			return {
				id,
				expected,
				observed: JSON.stringify(
					o.results.length === 1 ? o.results[0] : o.results,
				),
				host: hostStatusFact(o),
				violations: o.violations,
				pass: verdict.pass,
				reason: verdict.reason,
			};
		});
		return {
			results,
			runtime: observed[0]?.browser
				? browserRuntime(observed[0].browser)
				: null,
			pass: results.length > 0 && results.every((r) => r.pass),
		};
	} finally {
		removeWorkDir(workDir);
	}
}

// workerdRuntime reads the binary's own version ("workerd <date>") and adds
// the compatibility date and flags every run uses.
function workerdRuntime(host) {
	const r = spawnSync(host.binary, ["--version"], {
		encoding: "utf8",
		env: {},
		timeout: 5000,
	});
	const m = /^workerd (\d{4}-\d{2}-\d{2})$/.exec(String(r.stdout).trim());
	if (r.status !== 0 || !m) {
		return {
			reason: "workerd reported an unexpected version",
			detail: { output: String(r.stdout).slice(0, 200), status: r.status },
		};
	}
	// The compatibility date and flags are the driver's own settings; they are
	// recorded as declared facts, not as part of what the host reported.
	return { runtime: { name: "workerd", version: m[1] } };
}

// browserRuntime reads Browser.getVersion: product "HeadlessChrome/<x.y.z.w>".
function browserRuntime(version) {
	const m = /^HeadlessChrome\/(\d{1,4}\.\d{1,4}\.\d{1,6}\.\d{1,6})$/.exec(
		String(version.product),
	);
	if (!m) {
		return { invalid: String(version.product) };
	}
	return {
		name: "headless-chrome",
		version: m[1],
		revision: String(version.revision),
		v8: String(version.jsVersion),
		protocol: String(version.protocolVersion),
	};
}

// runRuntimeProbe reads the runtime's name and version from a process that
// runs only the probe module, never subject code.
async function runRuntimeProbe(host, budgetEnd) {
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
			remaining(budgetEnd),
			1024 * 1024,
		);
	} finally {
		removeWorkDir(workDir);
	}
	const failure = abnormal(observed);
	if (failure !== null) {
		return {
			reason: `runtime probe: ${failure.reason}`,
			detail: failure.detail,
		};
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
			reason: "runtime probe returned an unexpected result",
			detail: { results: JSON.stringify(observed.results) },
		};
	}
	const runtime = { name: got.name, version: got.version };
	if (typeof got.v8 === "string") {
		runtime.v8 = got.v8;
	}
	return { runtime };
}

// handshake runs the controls, a runtime probe and a load probe, and returns the handshake
// object plus the facts record written to stderr. controlSet overrides the
// expectations and sources (tests only); host may be a test host.
export async function handshake(subject, host, controlSet = {}) {
	const budgetEnd = Date.now() + HANDSHAKE_BUDGET_MS;
	const controls = await runControls(
		host,
		controlSet.expectations,
		controlSet.sources,
		budgetEnd,
	);
	const facts = {
		environment: host.env,
		host: {
			binary: { value: host.binary, provenance: "bridge-observed" },
			binary_sha256: {
				value: sha256File(host.binary),
				provenance: "bridge-observed",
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
	if (subject.package) {
		facts.subject.package = {
			file: { value: subject.package.file, provenance: "declared" },
			sha256: { value: subject.package.sha256, provenance: "bridge-observed" },
			files: {
				value: subject.package.fileCount,
				provenance: "bridge-observed",
			},
			source: { value: subject.package.source, provenance: "declared" },
		};
	}
	if (subject.manifest.profiles) {
		facts.subject.profiles = {
			value: subject.manifest.profiles,
			provenance: "declared",
		};
	}
	if (host.kind === "browser") {
		facts.host.csp_header = { value: host.csp, provenance: "declared" };
	}
	if (host.kind === "workerd") {
		facts.host.compatibility_date = {
			value: host.compatibilityDate,
			provenance: "declared",
		};
		facts.host.compatibility_flags = {
			value: host.compatibilityFlags,
			provenance: "declared",
		};
	}
	if (!controls.pass) {
		return {
			ok: false,
			facts,
			reason: "an environment control gave the wrong result",
		};
	}
	let probed;
	if (host.kind === "workerd") {
		probed = workerdRuntime(host);
	} else if (host.kind === "browser") {
		probed =
			controls.runtime && !controls.runtime.invalid
				? { runtime: controls.runtime }
				: {
						reason: "the browser reported an unexpected version",
						detail: { product: controls.runtime?.invalid ?? "" },
					};
	} else {
		probed = await runRuntimeProbe(host, budgetEnd);
	}
	if (!probed.runtime) {
		return { ok: false, facts, reason: probed.reason, detail: probed.detail };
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
		probe = await runIn(
			host,
			workDir,
			"shim.mjs",
			nonce,
			remaining(budgetEnd),
			1024 * 1024,
		);
	} finally {
		removeWorkDir(workDir);
	}
	facts.load_probe = {
		host: hostStatusFact(probe),
		violations: probe.violations,
		requests: probe.requests,
		config_sha256: probe.configSha256,
		provenance: "bridge-observed",
	};
	const failure = abnormal(probe);
	if (failure !== null) {
		return {
			ok: false,
			facts,
			reason: `load probe: ${failure.reason}`,
			detail: failure.detail,
		};
	}
	if (probe.results.length !== 1 || probe.malformed !== 0) {
		return {
			ok: false,
			facts,
			reason: "load probe returned other than one well-formed result line",
			detail: { results: probe.results.length, malformed: probe.malformed },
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
				reason: "subject identity differs from subject.json",
				detail: {
					reported_id: String(reported.id),
					reported_version: String(reported.version),
					declared_id: subject.manifest.id,
					declared_version: subject.manifest.version,
				},
			};
		}
		facts.load = { outcome: "loaded", provenance: "bridge-observed" };
	} else if (got.phase === "load" || got.phase === "describe") {
		// refused_by_policy only with an observed policy violation; otherwise
		// the load failed for the reason its error class gives.
		const violation = got.phase === "load" ? probe.violations?.[0] : undefined;
		facts.load = violation
			? {
					outcome: "refused_by_policy",
					directive: violation.directive,
					violation_type: violation.type,
					blocked: violation.blocked,
					error_class: got.error_class || "unknown",
					message: got.message || "",
					provenance: "bridge-observed",
				}
			: {
					outcome: "failed",
					error_class: got.error_class || "unknown",
					message: got.message || "",
					provenance: "bridge-observed",
				};
	} else {
		return {
			ok: false,
			facts,
			reason: "unexpected load probe phase",
			detail: { phase: JSON.stringify(got.phase) },
		};
	}
	const runtimeLabel =
		host.kind === "workerd"
			? `${runtime.name} ${runtime.version}, compatibility date ${host.compatibilityDate}`
			: `${runtime.name} ${runtime.version}`;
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

// acceptedProfiles returns the request profiles subject.json accepts for an
// operation.
function acceptedProfiles(manifest, operation) {
	const declared = manifest.profiles;
	if (declared === undefined) {
		return [];
	}
	if (Array.isArray(declared)) {
		return declared;
	}
	return Object.hasOwn(declared, operation) ? declared[operation] : [];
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
		throw new BridgeError(`request protocol is not ${PROTOCOL_VERSION}`, 3, {
			detail: { version: String(request.version) },
		});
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
	// A request profile must be one subject.json declares; without one the
	// subject uses its own defaults.
	const profile = typeof request.profile === "string" ? request.profile : "";
	if (
		profile !== "" &&
		!acceptedProfiles(subject.manifest, request.operation).includes(profile)
	) {
		return {
			...base,
			status: "unsupported",
			error_code: "unsupported_profile",
		};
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
			profile,
		);
		observed = await runIn(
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
				"host deadline exceeded; killed the host group",
				124,
				{
					holdMs: timeouts.holdMs,
					failure: fact,
					detail: { host_group: observed.pid },
				},
			);
		}
		// Only fatal signals are mirrored (by the driver); an exit code never
		// is, so a host cannot choose a code the coordinator reads as an
		// out-of-memory kill (137). The host's code is in the failure line.
		throw new BridgeError(`host terminated abnormally: ${failure.reason}`, 3, {
			hostSignal: fact.signal,
			failure: fact,
			detail: failure.detail,
		});
	}
	if (observed.results.length !== 1 || observed.malformed !== 0) {
		throw new BridgeError("expected exactly one result line", 3, {
			detail: {
				results: observed.results.length,
				malformed: observed.malformed,
				host_stderr: observed.stderr.trim().slice(0, 300),
			},
		});
	}
	const got = observed.results[0];
	if (got.phase === "load") {
		const violation = observed.violations?.[0];
		writeMessage(
			"js-host: ",
			violation ? "subject refused by policy" : "subject failed to load",
			{
				error_class: got.error_class,
				message: got.message,
				directive: violation?.directive,
				violation_type: violation?.type,
				blocked: violation?.blocked,
			},
		);
		return {
			...base,
			status: "unsupported",
			error_code: violation
				? "subject_refused_by_policy"
				: "subject_load_failed",
		};
	}
	// A case answered while the browser reported a policy violation is not
	// recorded as an answer: the subject hit the environment's policy, whatever
	// it returned.
	if (observed.violations?.length > 0) {
		writeMessage("js-host: ", "policy violation during the case", {
			violations: JSON.stringify(observed.violations),
		});
		return {
			...base,
			status: "unsupported",
			error_code: "policy_violation",
		};
	}
	if (got.threw) {
		throw new BridgeError("subject threw during the operation", 3, {
			detail: {
				operation: request.operation,
				error_class: got.error_class,
				message: got.message,
			},
		});
	}
	if (got.phase !== "run") {
		throw new BridgeError("unexpected result phase", 3, {
			detail: { phase: JSON.stringify(got.phase) },
		});
	}
	if (got.ok === true) {
		const bytes = Buffer.from(got.output_base64, "base64");
		// The subject's document count when it reports one (load_value over a
		// stream), else 1; 0 is omitted, as the v0 response omits it.
		const documents =
			typeof got.documents === "string" &&
			/^(0|[1-9][0-9]{0,15})$/.test(got.documents)
				? Number(got.documents)
				: 1;
		const response = {
			...base,
			status: "ok",
			output_sha256: sha256Hex(bytes),
			output_bytes: bytes.length,
		};
		if (documents > 0) {
			response.document_count = documents;
		}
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
			"subject declares the operation but does not export it",
			3,
			{ detail: { operation: request.operation } },
		);
	}
	if (got.bad_result) {
		throw new BridgeError("subject returned a malformed result", 3, {
			detail: { operation: request.operation },
		});
	}
	const mapped = Object.hasOwn(subject.manifest.codes, got.code)
		? subject.manifest.codes[got.code]
		: null;
	if (mapped === null) {
		throw new BridgeError("subject code has no mapping in subject.json", 3, {
			detail: { code: got.code },
		});
	}
	// A limit refusal is reported as refused_bounded, as the native drivers
	// do.
	return {
		...base,
		status: mapped.phase === "limit" ? "refused_bounded" : "error",
		error_phase: V0_PHASE[mapped.phase],
		error_code: mapped.kind,
	};
}
