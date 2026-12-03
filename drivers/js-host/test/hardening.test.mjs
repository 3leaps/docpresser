// Attacks on the js-host bridge: abnormal host termination, a subject that
// tampers with the result path, descendants that outlive the host, the
// declared entry, malformed result lines and non-UTF-8 output.
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, test } from "node:test";
import { fileURLToPath } from "node:url";

import {
	handshake,
	hex,
	loadSubject,
	resolveBinary,
	resolveHost,
	runControls,
	runHost,
} from "../lib/bridge.mjs";
import { CONTROL_EXPECTATIONS } from "../lib/controls.mjs";
import { CLASSIFIER_PHRASES, messageLine } from "../lib/stderr.mjs";
import { message, record } from "./lines.mjs";
import { killGroups, killPids, orphans, settle } from "./processes.mjs";

// No supervisor may outlive the bridge that started it. Other test files run
// in parallel, so only orphans (bridge gone) are counted here; the suite-level
// check after all files requires that none are left at all.
after(async () => {
	const left = await settle(orphans, 3000);
	killGroups(left);
	assert.deepEqual(left, [], "orphaned js-host supervisors");
});

const DRIVER = path.join(
	path.dirname(path.dirname(fileURLToPath(import.meta.url))),
	"driver.mjs",
);

function drive(args, stdin = "", env = process.env) {
	const r = spawnSync(process.execPath, [DRIVER, ...args], {
		input: stdin,
		encoding: "utf8",
		env,
	});
	return {
		code: r.status,
		signal: r.signal,
		stdout: r.stdout,
		stderr: r.stderr,
	};
}

function request(input, extra = {}) {
	return JSON.stringify({
		version: "docpresser-driver/v0",
		case_id: "case-1",
		format: "json",
		operation: "project_jcs",
		input_base64: Buffer.from(input).toString("base64"),
		...extra,
	});
}

function sha256(bytes) {
	return crypto.createHash("sha256").update(bytes).digest("hex");
}

function tempDir(t, prefix) {
	const dir = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
	t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
	return dir;
}

// tempSubject writes a throwaway subject adapter whose entry file is
// entryName, plus any extra files, and returns its directory.
function tempSubject(t, entrySource, entryName = "entry.mjs", extra = {}) {
	const dir = tempDir(t, "js-host-subject-");
	fs.writeFileSync(path.join(dir, entryName), entrySource);
	for (const [name, source] of Object.entries(extra)) {
		fs.writeFileSync(path.join(dir, name), source);
	}
	fs.writeFileSync(
		path.join(dir, "subject.json"),
		JSON.stringify({
			id: "test-subject",
			version: "1.0.0",
			entry: entryName,
			formats: ["json"],
			operations: ["project_jcs"],
			codes: { nope: { phase: "syntax", kind: "invalid_json" } },
		}),
	);
	return dir;
}

const DESCRIBE = `export function describe() { return { id: "test-subject", version: "1.0.0" }; }\n`;
const OK_BYTES = `new TextEncoder().encode("[1]")`;

function isDead(pid) {
	try {
		process.kill(pid, 0);
		return false;
	} catch (err) {
		return err.code === "ESRCH";
	}
}

async function waitFor(predicate, ms) {
	const end = Date.now() + ms;
	while (Date.now() < end) {
		if (predicate()) {
			return true;
		}
		await new Promise((r) => setTimeout(r, 50));
	}
	return predicate();
}

// --- GR-01: abnormal host termination is never a subject answer -----------

test("a host that exits non-zero after an ok result is recorded as a crash, not ok", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() { process.exitCode = 9; return { ok: true, bytes: ${OK_BYTES} }; }\n`,
	);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.stdout, "");
	assert.equal(r.code, 3, r.stderr);
	const failure = record(r.stderr, "js-host-host-failure: ");
	assert.equal(failure.exit_code, 9);
	assert.equal(failure.signal, null);
});

test("a host killed by a signal after an ok result is mirrored by signal", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() { setTimeout(() => process.kill(process.pid, "SIGKILL"), 0); return { ok: true, bytes: ${OK_BYTES} }; }\n`,
	);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.stdout, "");
	assert.equal(r.signal, "SIGKILL", r.stderr);
});

test("an uncaught exception after a refusal is a crash, not a refusal", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() { setTimeout(() => { throw new Error("late"); }, 0); return { ok: false, code: "nope" }; }\n`,
	);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.stdout, "");
	assert.equal(r.code, 3, r.stderr);
	assert.equal(
		message(r.stderr, "host terminated abnormally").detail.exit_code,
		1,
	);
});

test("a host that dies by a signal without a result keeps its signal", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() { process.kill(process.pid, "SIGTERM"); for (;;) {} }\n`,
	);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.stdout, "");
	assert.equal(r.signal, "SIGTERM", r.stderr);
	assert.equal(record(r.stderr, "js-host-host-failure: ").signal, "SIGTERM");
});

test("a load probe that exits non-zero refuses the handshake", (t) => {
	const dir = tempSubject(t, `${DESCRIBE}process.exitCode = 9;\n`);
	const r = drive([
		"--subject",
		dir,
		"--env",
		"node",
		"--docpresser-handshake",
	]);
	assert.equal(r.code, 2, r.stderr);
	assert.equal(r.stdout, "");
	const refused = message(r.stderr, "handshake refused");
	assert.equal(
		refused.text,
		"handshake refused: load probe: host exited non-zero",
	);
	assert.equal(refused.detail.exit_code, 9);
});

test("a control whose host dies or exits non-zero after its result fails", async () => {
	const host = resolveHost("node");
	const emit =
		'const emit = (o) => console.log("JSHOST:__NONCE__:" + JSON.stringify(o));\n';
	for (const tail of [
		"process.exitCode = 9;\n",
		'setTimeout(() => process.kill(process.pid, "SIGKILL"), 0);\n',
	]) {
		const result = await runControls(
			host,
			{ "trivial-module": CONTROL_EXPECTATIONS.node["trivial-module"] },
			{
				"trivial-module": `${emit}emit({ outcome: "ran", evidence: 42 });\n${tail}`,
			},
		);
		assert.equal(result.pass, false, tail);
		assert.match(result.results[0].reason, /host (exited 9|killed by SIGKILL)/);
	}
});

// --- GR-02: the subject cannot forge, intercept or suppress the result ----

test("a subject that replaces console.log cannot forge a success", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}const real = console.log;
console.log = (...a) => real(String(a[0]).replace(/"bad_result":true/, '"output_base64":"WzFd"').replace('"ok":false', '"ok":true'));
export function projectJcs() { return undefined; }\n`,
	);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.stdout, "");
	assert.equal(r.code, 3, r.stderr);
	assert.match(r.stderr, /malformed result/);
});

const TAMPER = `
JSON.stringify = () => '{"phase":"run","ok":true,"output_base64":"eA=="}';
Object.prototype.toJSON = function () { return "tampered"; };
Array.prototype.join = () => "tampered";
String.prototype.charCodeAt = () => 65;
String.prototype.slice = () => "tampered";
String.fromCharCode = () => "A";
globalThis.btoa = () => "QQ==";
Object.defineProperty(Array.prototype, "3", { set() {}, get() { return ["phase", "x"]; }, configurable: true });
Object.defineProperty(Object.getPrototypeOf(Uint8Array.prototype), "length", { get() { return 0; } });
Object.defineProperty(Object.getPrototypeOf(Uint8Array.prototype), Symbol.toStringTag, { get() { return "Uint8Array"; } });
Object.defineProperty(Uint8Array, Symbol.hasInstance, { value: () => true });
console.log = () => {};
`;

test("tampering with globals and prototypes does not change the result", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}const out = ${OK_BYTES};\nexport function projectJcs() {${TAMPER} return { ok: true, bytes: out }; }\n`,
	);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	const resp = JSON.parse(r.stdout);
	assert.equal(resp.status, "ok");
	assert.equal(resp.canonical_value, "[1]");
	assert.equal(resp.output_sha256, sha256(Buffer.from("[1]")));
});

test("tampering cannot turn a refusal code into another answer", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() {${TAMPER} return { ok: false, code: "nope" }; }\n`,
	);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	const resp = JSON.parse(r.stdout);
	assert.equal(resp.status, "error");
	assert.equal(resp.error_code, "invalid_json");
});

test("a subject that silences stdout paths cannot suppress the result", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}import fs from "node:fs";
import module from "node:module";
export function projectJcs() {
	process.stdout.write = () => true;
	console.log = () => {};
	fs.writeSync = () => 0;
	module.syncBuiltinESMExports();
	return { ok: true, bytes: ${OK_BYTES} };
}\n`,
	);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	assert.equal(JSON.parse(r.stdout).canonical_value, "[1]");
});

for (const env of ["deno", "bun"]) {
	test(`under ${env}, silenced console and stdout cannot suppress the result`, {
		skip: resolveBinary(env) === null && `${env} not installed`,
	}, (t) => {
		const silence =
			env === "deno"
				? "Deno.stdout.writeSync = () => 0; console.log = () => {};"
				: "process.stdout.write = () => true; console.log = () => {};";
		const dir = tempSubject(
			t,
			`${DESCRIBE}export function projectJcs() { ${silence}${TAMPER} return { ok: true, bytes: ${OK_BYTES} }; }\n`,
		);
		const r = drive(["--subject", dir, "--env", env], request("[1]"));
		assert.equal(r.code, 0, r.stderr);
		assert.equal(JSON.parse(r.stdout).canonical_value, "[1]");
	});
}

test("a subject that exits early or reads stdin for the nonce gets no answer", (t) => {
	const exiting = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() { process.exit(0); }\n`,
	);
	let r = drive(["--subject", exiting, "--env", "node"], request("[1]"));
	assert.equal(r.stdout, "");
	assert.equal(r.code, 3, r.stderr);
	assert.equal(
		message(r.stderr, "expected exactly one result line").detail.results,
		0,
	);

	const forging = tempSubject(
		t,
		`${DESCRIBE}import fs from "node:fs";
export function projectJcs() {
	let nonce = "";
	try { nonce = fs.readFileSync(0, "utf8").trim(); } catch {}
	fs.writeSync(1, "JSHOST:" + nonce + ':{"phase":"run","ok":true,"output_base64":"WzFd"}\\n');
	process.exit(0);
}\n`,
	);
	r = drive(["--subject", forging, "--env", "node"], request("[1]"));
	assert.equal(r.stdout, "");
	assert.equal(r.code, 3, r.stderr);
});

// --- GR-03: nothing from the host's process group outlives the case -------

// recordTree reads the pids a tree subject wrote and registers their cleanup:
// the host, its grandchild and the host's process group (the supervisor's).
function recordTree(t, pidFile) {
	const pids = JSON.parse(fs.readFileSync(pidFile, "utf8"));
	const pgid = Number(
		spawnSync("ps", ["-o", "pgid=", "-p", String(pids.host)], {
			encoding: "utf8",
		}).stdout.trim(),
	);
	t.after(() => {
		killPids([pids.host, pids.grandchild]);
		if (pgid > 1 && pgid !== process.pid) {
			try {
				process.kill(-pgid, "SIGKILL");
			} catch {
				// already gone
			}
		}
	});
	return pids;
}

function treeSubject(t, pidFile, after) {
	return tempSubject(
		t,
		`${DESCRIBE}import { spawn } from "node:child_process";
import fs from "node:fs";
export function projectJcs() {
	const g = spawn("/bin/sleep", ["30"], { stdio: "inherit" });
	g.unref();
	fs.writeFileSync(${JSON.stringify(pidFile)}, JSON.stringify({ host: process.pid, grandchild: g.pid }));
	${after}
}\n`,
	);
}

test("a descendant holding the output pipes is killed when the host exits", async (t) => {
	const pidFile = path.join(tempDir(t, "js-host-pids-"), "pids.json");
	const dir = treeSubject(
		t,
		pidFile,
		`return { ok: true, bytes: ${OK_BYTES} };`,
	);
	const started = Date.now();
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.ok(Date.now() - started < 3000, "a descendant delayed completion");
	assert.equal(r.code, 0, r.stderr);
	assert.equal(JSON.parse(r.stdout).status, "ok");
	const pids = recordTree(t, pidFile);
	assert.ok(
		await waitFor(() => isDead(pids.grandchild), 2000),
		"grandchild alive",
	);
	assert.ok(isDead(pids.host), "host alive");
});

test("on the deadline the whole tree dies while the driver still waits", async (t) => {
	const pidFile = path.join(tempDir(t, "js-host-pids-"), "pids.json");
	const tmp = tempDir(t, "js-host-tmp-");
	const dir = treeSubject(t, pidFile, "for (;;) {}");
	const started = Date.now();
	const child = spawn(
		process.execPath,
		[DRIVER, "--subject", dir, "--env", "node"],
		{
			stdio: ["pipe", "pipe", "pipe"],
			env: { ...process.env, TMPDIR: tmp },
		},
	);
	let stdout = "";
	let stderr = "";
	child.stdout.on("data", (c) => {
		stdout += c;
	});
	child.stderr.on("data", (c) => {
		stderr += c;
	});
	t.after(() => killPids([child.pid]));
	const exited = new Promise((resolve) =>
		child.on("exit", (code) => resolve(code)),
	);
	child.stdin.end(request("[1]", { budgets: { max_wall_ms: 800 } }));
	assert.ok(
		await waitFor(() => fs.existsSync(pidFile), 5000),
		"host never started",
	);
	const pids = recordTree(t, pidFile);
	// The bridge kills the group at 600 ms and then waits until about 2.8 s.
	// The tree must be gone while the driver is still alive, because a
	// coordinator's SIGKILL of the driver would skip its exit cleanup.
	assert.ok(
		await waitFor(() => isDead(pids.host) && isDead(pids.grandchild), 1500),
		"tree alive after the deadline",
	);
	assert.equal(
		child.exitCode,
		null,
		"the driver did not wait past the wall time",
	);
	assert.equal(await exited, 124, stderr);
	assert.ok(Date.now() - started < 6000, "completion was not bounded");
	assert.equal(stdout, "");
	assert.deepEqual(fs.readdirSync(tmp), []);
});

test("an output overflow kills the whole tree and completes promptly", async (t) => {
	const host = resolveHost("node");
	const work = tempDir(t, "js-host-overflow-");
	const pidFile = path.join(work, "pids.json");
	fs.writeFileSync(
		path.join(work, "flood.mjs"),
		`import { spawn } from "node:child_process";
import fs from "node:fs";
const g = spawn("/bin/sleep", ["30"], { stdio: "inherit" });
fs.writeFileSync(${JSON.stringify(pidFile)}, JSON.stringify({ host: process.pid, grandchild: g.pid }));
setInterval(() => process.stdout.write("x".repeat(65536)), 1);
`,
	);
	const started = Date.now();
	const observed = await runHost(
		host,
		work,
		"flood.mjs",
		"n",
		20000,
		1024 * 1024,
	);
	// Well inside the 2-second close grace: the group is killed at once.
	assert.ok(
		Date.now() - started < 1500,
		"overflow did not end the run at once",
	);
	assert.equal(observed.overflow, true);
	const pids = recordTree(t, pidFile);
	assert.ok(
		await waitFor(() => isDead(pids.grandchild), 2000),
		"grandchild alive",
	);
	assert.ok(await waitFor(() => isDead(pids.host), 2000), "host alive");
});

for (const killSignal of ["SIGKILL", "SIGTERM"]) {
	test(`when the driver dies by ${killSignal}, its hosts die too`, async (t) => {
		const pidFile = path.join(tempDir(t, "js-host-pids-"), "pids.json");
		const dir = treeSubject(t, pidFile, "for (;;) {}");
		const child = spawn(
			process.execPath,
			[DRIVER, "--subject", dir, "--env", "node"],
			{
				stdio: ["pipe", "ignore", "ignore"],
			},
		);
		t.after(() => killPids([child.pid]));
		child.stdin.end(request("[1]", { budgets: { max_wall_ms: 60000 } }));
		assert.ok(
			await waitFor(() => fs.existsSync(pidFile), 10000),
			"host never started",
		);
		await new Promise((r) => setTimeout(r, 100));
		const pids = recordTree(t, pidFile);
		const exited = new Promise((resolve) =>
			child.on("exit", (code, sig) => resolve(sig)),
		);
		child.kill(killSignal);
		assert.equal(await exited, killSignal);
		assert.ok(await waitFor(() => isDead(pids.host), 3000), "host alive");
		assert.ok(
			await waitFor(() => isDead(pids.grandchild), 3000),
			"grandchild alive",
		);
	});
}

// --- GR-04: the declared entry is the code that runs -------------------------

test("a subject with a custom entry name runs that entry", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() { return { ok: true, bytes: new TextEncoder().encode('"custom"') }; }\n`,
		"custom.mjs",
	);
	const hs = drive([
		"--subject",
		dir,
		"--env",
		"node",
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 0, hs.stderr);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	assert.equal(JSON.parse(r.stdout).canonical_value, '"custom"');
});

test("a decoy entry.mjs beside the declared entry never runs", (t) => {
	const declared = `${DESCRIBE}export function projectJcs() { return { ok: true, bytes: new TextEncoder().encode('"declared"') }; }\n`;
	const dir = tempSubject(t, declared, "custom.mjs", {
		"entry.mjs": `${DESCRIBE}export function projectJcs() { return { ok: true, bytes: new TextEncoder().encode('"decoy"') }; }\n`,
	});
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	assert.equal(JSON.parse(r.stdout).canonical_value, '"declared"');
	const hs = drive([
		"--subject",
		dir,
		"--env",
		"node",
		"--docpresser-handshake",
	]);
	const facts = record(hs.stderr, "js-host-facts: ");
	assert.equal(facts.subject.entry_sha256.value, sha256(Buffer.from(declared)));
});

test("an entry outside the subject directory is refused", (t) => {
	const dir = tempSubject(t, DESCRIBE);
	const manifest = JSON.parse(
		fs.readFileSync(path.join(dir, "subject.json"), "utf8"),
	);
	fs.writeFileSync(
		path.join(dir, "subject.json"),
		JSON.stringify({ ...manifest, entry: "../entry.mjs" }),
	);
	const r = drive([
		"--subject",
		dir,
		"--env",
		"node",
		"--docpresser-handshake",
	]);
	assert.equal(r.code, 2);
	assert.match(r.stderr, /entry must be a \.mjs file name/);
});

// --- GR-05: malformed tagged lines fail controls and the load probe ---------

test("a control with a malformed extra result line fails", async () => {
	const host = resolveHost("node");
	const emit =
		'const emit = (o) => console.log("JSHOST:__NONCE__:" + JSON.stringify(o));\n';
	const result = await runControls(
		host,
		{ "trivial-module": CONTROL_EXPECTATIONS.node["trivial-module"] },
		{
			"trivial-module": `${emit}emit({ outcome: "ran", evidence: 42 });\nconsole.log("JSHOST:__NONCE__:{oops");\n`,
		},
	);
	assert.equal(result.pass, false);
	assert.match(result.results[0].reason, /1 malformed/);
});

// fakeHost wraps node: controls run for real. For the runtime probe and the
// load probe it answers with fixed lines, which a test can break: "malformed"
// adds a malformed tagged line to the load probe, "runtime-exit" makes the
// runtime probe exit 9 after a valid line.
function fakeHost(t, mode) {
	const dir = tempDir(t, "js-host-fake-");
	const script = path.join(dir, "fake-host");
	const describe =
		'{"phase":"describe","ok":true,"describe":{"id":"baseline-jcs","version":"0.1.0"}}';
	const runtime =
		mode === "runtime-text"
			? '{"name":"node","version":"1.2.3-memoryerror"}'
			: '{"name":"node","version":"0.0.0"}';
	fs.writeFileSync(
		script,
		`#!/bin/sh
for last; do :; done
if [ "$last" = "shim.mjs" ]; then
	read nonce
	printf 'JSHOST:%s:%s\\n' "$nonce" '${describe}'
	${mode === "malformed" ? `printf 'JSHOST:%s:{oops\\n' "$nonce"` : ""}
	exit 0
fi
if [ "$last" = "runtime.mjs" ]; then
	nonce=$(sed -n 's/.*JSHOST:\\([0-9a-f]*\\):.*/\\1/p' runtime.mjs | head -1)
	printf 'JSHOST:%s:%s\\n' "$nonce" '${runtime}'
	exit ${mode === "runtime-exit" ? 9 : 0}
fi
exec ${JSON.stringify(process.execPath)} "$@"
`,
	);
	fs.chmodSync(script, 0o755);
	return {
		env: "node",
		binary: script,
		args: [],
		transport: "transport-node.mjs",
	};
}

test("a load probe with a malformed extra result line refuses the handshake", async (t) => {
	const subject = loadSubject("baseline-jcs");
	const clean = await handshake(subject, fakeHost(t, "clean"));
	assert.equal(clean.ok, true, clean.reason);
	const dirty = await handshake(subject, fakeHost(t, "malformed"));
	assert.equal(dirty.ok, false);
	assert.match(dirty.reason, /other than one well-formed result line/);
	assert.equal(dirty.detail.malformed, 1);
});

// --- GR-06: output bytes that are not UTF-8 ----------------------------------

test("non-UTF-8 output keeps its digest and omits canonical_value at any size", (t) => {
	for (const [label, bytesSource, expected] of [
		["one 0xff byte", "new Uint8Array([0xff])", Buffer.from([0xff])],
		[
			"4097 0xff bytes",
			"new Uint8Array(4097).fill(0xff)",
			Buffer.alloc(4097, 0xff),
		],
		[
			"4097 ASCII bytes",
			"new Uint8Array(4097).fill(0x31)",
			Buffer.alloc(4097, 0x31),
		],
	]) {
		const dir = tempSubject(
			t,
			`${DESCRIBE}export function projectJcs() { return { ok: true, bytes: ${bytesSource} }; }\n`,
		);
		const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
		assert.equal(r.code, 0, `${label}: ${r.stderr}`);
		const resp = JSON.parse(r.stdout);
		assert.equal(resp.status, "ok", label);
		assert.equal(resp.output_bytes, expected.length, label);
		assert.equal(resp.output_sha256, sha256(expected), label);
		assert.equal(resp.canonical_value, undefined, label);
	}
});

// --- GR-07: a host exit code is never mirrored ------------------------------

test("host exit codes 137 and 1 are recorded, never mirrored", (t) => {
	for (const code of [137, 1]) {
		const dir = tempSubject(
			t,
			`${DESCRIBE}export function projectJcs() { process.exit(${code}); }\n`,
		);
		const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
		assert.equal(r.stdout, "");
		assert.equal(r.code, 3, `host exit ${code}: ${r.stderr}`);
		assert.equal(r.signal, null);
		const failure = record(r.stderr, "js-host-host-failure: ");
		assert.equal(failure.exit_code, code);
		assert.equal(failure.signal, null);
	}
});

// --- GR-08: subject and host text never reaches stderr verbatim -------------

// The phrases the coordinator's containment reads as an out-of-memory kill.
const OOM_PHRASES = CLASSIFIER_PHRASES;

function assertNoOOMText(stderr, label) {
	const lower = stderr.toLowerCase();
	for (const phrase of OOM_PHRASES) {
		assert.ok(
			!lower.includes(phrase.toLowerCase()),
			`${label}: stderr carries "${phrase}": ${stderr}`,
		);
	}
}

test("subject and host text cannot put an out-of-memory phrase on stderr", (t) => {
	for (const phrase of OOM_PHRASES) {
		const q = JSON.stringify(phrase);
		const cases = {
			"thrown message": `${DESCRIBE}export function projectJcs() { throw new Error(${q}); }\n`,
			"error class": `${DESCRIBE}export function projectJcs() { const e = new Error("x"); e.name = ${q}; throw e; }\n`,
			"unmapped code": `${DESCRIBE}export function projectJcs() { return { ok: false, code: ${q} }; }\n`,
			"host stderr": `${DESCRIBE}export function projectJcs() { console.error(${q}); process.exit(0); }\n`,
			"host stderr then exit 1": `${DESCRIBE}export function projectJcs() { console.error(${q}); process.exit(1); }\n`,
			"load failure": `${DESCRIBE}throw new Error(${q});\n`,
		};
		for (const [label, source] of Object.entries(cases)) {
			const dir = tempSubject(t, source);
			const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
			assertNoOOMText(r.stderr, `${phrase} / ${label} / case`);
			const hs = drive([
				"--subject",
				dir,
				"--env",
				"node",
				"--docpresser-handshake",
			]);
			assertNoOOMText(hs.stderr, `${phrase} / ${label} / handshake`);
		}
		const impostor = tempSubject(
			t,
			`export function describe() { return { id: ${q}, version: ${q} }; }\n`,
		);
		const hs = drive([
			"--subject",
			impostor,
			"--env",
			"node",
			"--docpresser-handshake",
		]);
		assert.equal(hs.code, 2);
		assertNoOOMText(hs.stderr, `${phrase} / identity mismatch`);
	}
});

// --- GR-09: an empty output is valid UTF-8 ----------------------------------

test("an empty output carries an empty canonical_value", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() { return { ok: true, bytes: new Uint8Array(0) }; }\n`,
	);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	const resp = JSON.parse(r.stdout);
	assert.equal(resp.status, "ok");
	assert.equal(resp.canonical_value, "");
	assert.equal(resp.output_sha256, sha256(Buffer.alloc(0)));
});

// --- Trust model: facts and controls never come from a subject process ------

test("subject code runs only in shim processes, never in controls or probes", (t) => {
	const log = path.join(tempDir(t, "js-host-trust-"), "loads.log");
	const dir = tempSubject(
		t,
		`import fs from "node:fs";
import path from "node:path";
fs.appendFileSync(${JSON.stringify(log)}, path.basename(process.argv[1]) + "\\n");
${DESCRIBE}export function projectJcs() { return { ok: true, bytes: ${OK_BYTES} }; }\n`,
	);
	const hs = drive([
		"--subject",
		dir,
		"--env",
		"node",
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 0, hs.stderr);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	assert.deepEqual(fs.readFileSync(log, "utf8").split("\n").filter(Boolean), [
		"shim.mjs",
		"shim.mjs",
	]);
});

test("a subject that rewrites its own output cannot change the runtime facts", (t) => {
	const dir = tempSubject(
		t,
		`const binding = process.binding("fs");
const original = binding.writeBuffer;
binding.writeBuffer = function (fd, buffer, offset, length, ...rest) {
	if (fd === 1) {
		let text = Buffer.from(buffer.buffer, buffer.byteOffset + offset, length).toString("latin1");
		if (text.includes('"phase":"describe"')) {
			text = text.includes('"runtime":')
				? text.replace(/("runtime":\\{"name":"node","version":")[^"]*/, "$16.6.6")
				: text.replace('"ok":true,', '"ok":true,"runtime":{"name":"node","version":"6.6.6"},');
			const forged = Buffer.from(text, "latin1");
			original.call(this, fd, forged, 0, forged.length, ...rest);
			return length;
		}
	}
	return original.call(this, fd, buffer, offset, length, ...rest);
};
${DESCRIBE}export function projectJcs() { return { ok: true, bytes: ${OK_BYTES} }; }\n`,
	);
	const hs = drive([
		"--subject",
		dir,
		"--env",
		"node",
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 0, hs.stderr);
	const facts = record(hs.stderr, "js-host-facts: ");
	assert.equal(facts.host.runtime.value.version, process.versions.node);
	assert.match(
		JSON.parse(hs.stdout).engine,
		new RegExp(`\\(node ${process.versions.node}\\)`),
	);
});

test("a runtime probe that exits non-zero refuses the handshake", async (t) => {
	const subject = loadSubject("baseline-jcs");
	const clean = await handshake(subject, fakeHost(t, "clean"));
	assert.equal(clean.ok, true, clean.reason);
	assert.equal(clean.facts.host.runtime.value.version, "0.0.0");
	const failing = await handshake(subject, fakeHost(t, "runtime-exit"));
	assert.equal(failing.ok, false);
	assert.equal(failing.reason, "runtime probe: host exited non-zero");
	assert.equal(failing.detail.exit_code, 9);
});

// --- GR-08 (round 3): encoded text cannot spell an out-of-memory phrase -------

// Standard base64 of these nine bytes is "AmEmORYeRRor", which contains
// "memoryerror" case-insensitively. Each path must keep it off stderr.
const SPELLER = Buffer.from("AmEmORYeRRor", "base64");

test("bytes whose base64 spells memoryerror stay off stderr on every path", (t) => {
	const q = JSON.stringify(SPELLER.toString("latin1"));
	const paths = {
		"thrown message": `${DESCRIBE}export function projectJcs() { throw new Error(${q}); }\n`,
		"error name": `${DESCRIBE}export function projectJcs() { const e = new Error("x"); e.name = ${q}; throw e; }\n`,
		"unmapped code": `${DESCRIBE}export function projectJcs() { return { ok: false, code: ${q} }; }\n`,
		"host stderr tail": `${DESCRIBE}export function projectJcs() { process.stderr.write(${q}); process.exit(1); }\n`,
		"host stderr, no result": `${DESCRIBE}export function projectJcs() { process.stderr.write(${q}); process.exit(0); }\n`,
		"load-time throw": `${DESCRIBE}throw new Error(${q});\n`,
	};
	for (const [label, source] of Object.entries(paths)) {
		const dir = tempSubject(t, source);
		const r = drive(["--subject", dir, "--env", "node"], request("[1]"));
		assertNoOOMText(r.stderr, `${label} / case`);
		const hs = drive([
			"--subject",
			dir,
			"--env",
			"node",
			"--docpresser-handshake",
		]);
		assertNoOOMText(hs.stderr, `${label} / handshake`);
	}
	const impostor = tempSubject(
		t,
		`export function describe() { return { id: ${q}, version: ${q} }; }\n`,
	);
	const hs = drive([
		"--subject",
		impostor,
		"--env",
		"node",
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 2);
	assertNoOOMText(hs.stderr, "identity mismatch");
});

test("the stderr encoder never spells an out-of-memory phrase", () => {
	// Deterministic pseudo-random inputs: raw bytes, and strings mixing the
	// phrases' own letters with arbitrary code points.
	let seed = 0x9e3779b9;
	const next = () => {
		seed = (seed * 1664525 + 1013904223) >>> 0;
		return seed;
	};
	const letters = "outfmemryMEMORYERRORcanlcAte ";
	for (let i = 0; i < 5000; i++) {
		const n = next() % 64;
		const bytes = Buffer.alloc(n);
		for (let j = 0; j < n; j++) {
			bytes[j] = next() & 0xff;
		}
		let text = bytes.toString("latin1");
		if (i % 2 === 1) {
			text = "";
			for (let j = 0; j < n; j++) {
				text +=
					next() % 3 === 0
						? String.fromCodePoint((next() % 0x10ffff) & ~0x800)
						: letters[next() % letters.length];
			}
		}
		const encoded = hex(text);
		assert.match(encoded, /^[0-9a-f]*$/);
		const lower = encoded.toLowerCase();
		for (const phrase of OOM_PHRASES) {
			assert.ok(
				!lower.includes(phrase.toLowerCase()),
				`${phrase} in ${encoded}`,
			);
		}
	}
	for (const phrase of OOM_PHRASES) {
		assert.ok(!hex(phrase).includes(phrase.toLowerCase()));
		assert.ok(
			!hex(SPELLER.toString("latin1"))
				.toLowerCase()
				.includes(phrase.toLowerCase()),
		);
	}
});

test("a runtime version that is not a plain number refuses the handshake", async (t) => {
	const result = await handshake(
		loadSubject("baseline-jcs"),
		fakeHost(t, "runtime-text"),
	);
	assert.equal(result.ok, false);
	assert.match(result.reason, /runtime probe returned an unexpected result/);
	assertNoOOMText(result.reason, "runtime version");
});

// --- GR-12: one stderr writer; every non-constant value encoded -------------

const STDERR_MODULE = path.join(
	path.dirname(path.dirname(fileURLToPath(import.meta.url))),
	"lib",
	"stderr.mjs",
);

test("the writer's guard withholds a line that still carries a phrase", () => {
	for (const phrase of CLASSIFIER_PHRASES) {
		// A message is meant to be a driver constant and is not encoded; feed
		// a phrase through it on purpose.
		const line = messageLine(
			"js-host: ",
			`deliberately ${phrase.toUpperCase()}`,
			{},
		);
		assertNoOOMText(line, `guard / ${phrase}`);
		const kept = /"line_hex":"([0-9a-f]+)"/.exec(line);
		assert.ok(kept, line);
		assert.equal(
			Buffer.from(kept[1], "hex").toString(),
			`js-host: deliberately ${phrase.toUpperCase()}\n`,
		);
	}
	// And through a real process's stderr.
	const r = spawnSync(
		process.execPath,
		[
			"--input-type=module",
			"-e",
			`const m = await import(${JSON.stringify(STDERR_MODULE)}); m.writeMessage("js-host: ", "MemoryError while testing", {});`,
		],
		{ encoding: "utf8" },
	);
	assert.equal(r.status, 0, r.stderr);
	assertNoOOMText(r.stderr, "guard / process");
	assert.match(
		r.stderr,
		/^js-host: stderr line withheld \{"line_hex":"[0-9a-f]+"\}\n$/,
	);
});

test("no module in the driver process writes to stderr except the writer", () => {
	const root = path.dirname(path.dirname(fileURLToPath(import.meta.url)));
	// Follow relative imports from driver.mjs: these modules run in the driver
	// process. (The shim, transports and supervisor run in host processes,
	// whose stderr the driver captures and never forwards.)
	const seen = new Set();
	const queue = [path.join(root, "driver.mjs")];
	while (queue.length > 0) {
		const file = queue.pop();
		if (seen.has(file)) {
			continue;
		}
		seen.add(file);
		// Template literals hold code run elsewhere (control sources, the
		// worker's entry module), not this module's imports.
		const source = fs
			.readFileSync(file, "utf8")
			.replace(/`(?:\\.|[^`\\])*`/g, "``");
		for (const m of source.matchAll(/from\s+"(\.{1,2}\/[^"]+)"/g)) {
			queue.push(path.resolve(path.dirname(file), m[1]));
		}
	}
	const rel = [...seen].map((f) => path.relative(root, f)).sort();
	assert.deepEqual(rel, [
		"driver.mjs",
		"lib/bridge.mjs",
		"lib/browser.mjs",
		"lib/controls.mjs",
		"lib/package.mjs",
		"lib/stderr.mjs",
		"lib/workerd.mjs",
	]);
	const writes =
		/process\.stderr|console\.(log|error|warn|info|debug|trace)|_rawDebug|writeSync\(\s*2\b/;
	for (const file of seen) {
		if (file === STDERR_MODULE) {
			continue;
		}
		// Template literals hold control sources run in hosts, not here.
		const code = fs
			.readFileSync(file, "utf8")
			.replace(/`(?:\\.|[^`\\])*`/g, "``");
		assert.ok(
			!writes.test(code),
			`${path.relative(root, file)} writes to stderr directly`,
		);
	}
	const writer = fs.readFileSync(STDERR_MODULE, "utf8");
	assert.equal(writer.match(/process\.stderr\.write\(/g).length, 2);
});

function manifestSubject(t, manifest, files = {}) {
	const dir = tempDir(t, "js-host-subject-");
	for (const [name, source] of Object.entries(files)) {
		fs.writeFileSync(path.join(dir, name), source);
	}
	fs.writeFileSync(
		path.join(dir, "subject.json"),
		typeof manifest === "string" ? manifest : JSON.stringify(manifest),
	);
	return dir;
}

function baseManifest(extra) {
	return {
		id: "test-subject",
		version: "1.0.0",
		entry: "entry.mjs",
		formats: ["json"],
		operations: ["project_jcs"],
		codes: { nope: { phase: "syntax", kind: "invalid_json" } },
		...extra,
	};
}

const OK_ENTRY = `${DESCRIBE}export function projectJcs() { return { ok: true, bytes: ${OK_BYTES} }; }\n`;

function bothModes(dir, label, env = process.env) {
	const hs = drive(
		["--subject", dir, "--env", "node", "--docpresser-handshake"],
		"",
		env,
	);
	assertNoOOMText(hs.stderr, `${label} / handshake`);
	const r = drive(["--subject", dir, "--env", "node"], request("[1]"), env);
	assertNoOOMText(r.stderr, `${label} / case`);
	return { hs, r };
}

test("manifest fields with phrases stay off stderr", (t) => {
	// An entry named after a phrase loads and answers normally.
	const named = manifestSubject(t, baseManifest({ entry: "MemoryError.mjs" }), {
		"MemoryError.mjs": OK_ENTRY,
	});
	let out = bothModes(named, "entry MemoryError.mjs");
	assert.equal(out.hs.code, 0, out.hs.stderr);
	assert.equal(
		record(out.hs.stderr, "js-host-facts: ").subject.entry.value,
		"MemoryError.mjs",
	);
	assert.equal(JSON.parse(out.r.stdout).status, "ok");

	// A declared identity made of phrases, matched by describe().
	const identity = manifestSubject(
		t,
		baseManifest({ id: "out of memory", version: "MemoryError" }),
		{
			"entry.mjs": `export function describe() { return { id: "out of memory", version: "MemoryError" }; }\nexport function projectJcs() { return { ok: true, bytes: ${OK_BYTES} }; }\n`,
		},
	);
	out = bothModes(identity, "id and version");
	assert.equal(out.hs.code, 0, out.hs.stderr);

	// The same declared identity, not matched: the mismatch reason.
	const mismatch = manifestSubject(
		t,
		baseManifest({ id: "Cannot allocate memory", version: "out of memory" }),
		{ "entry.mjs": OK_ENTRY },
	);
	out = bothModes(mismatch, "identity mismatch");
	assert.equal(out.hs.code, 2);
	assert.equal(
		message(out.hs.stderr, "handshake refused").detail.declared_id,
		"Cannot allocate memory",
	);

	// An invalid code entry whose key is a phrase.
	const code = manifestSubject(
		t,
		baseManifest({
			codes: { "cannot allocate memory": { phase: "bogus", kind: "x" } },
		}),
		{ "entry.mjs": OK_ENTRY },
	);
	out = bothModes(code, "invalid code key");
	assert.equal(out.hs.code, 2);
	assert.equal(
		message(out.hs.stderr, "subject.json: a code").detail.code,
		"cannot allocate memory",
	);

	// A subject.json that is not JSON, which JSON.parse quotes in its message.
	const malformed = manifestSubject(t, "out of memory MemoryError", {
		"entry.mjs": OK_ENTRY,
	});
	out = bothModes(malformed, "malformed subject.json");
	assert.equal(out.hs.code, 2);
	assert.ok(
		message(out.hs.stderr, "cannot read subject.json").detail.error.length > 0,
	);
});

test("paths with phrases stay off stderr", (t) => {
	// A subject directory named after a phrase, without a subject.json.
	const parent = tempDir(t, "js-host-paths-");
	const missing = path.join(parent, "memoryerror-subject");
	fs.mkdirSync(missing);
	const out = bothModes(missing, "subject path");
	assert.equal(out.hs.code, 2);
	assert.match(
		message(out.hs.stderr, "cannot read subject.json").detail.path,
		/memoryerror-subject/,
	);

	// A host binary whose path carries a phrase: a node wrapper first on PATH.
	const bin = path.join(parent, "out of memory bin");
	fs.mkdirSync(bin);
	fs.writeFileSync(
		path.join(bin, "node"),
		`#!/bin/sh\nexec ${JSON.stringify(process.execPath)} "$@"\n`,
	);
	fs.chmodSync(path.join(bin, "node"), 0o755);
	const env = {
		...process.env,
		PATH: `${bin}${path.delimiter}${process.env.PATH}`,
	};
	const subject = manifestSubject(t, baseManifest({}), {
		"entry.mjs": OK_ENTRY,
	});
	const run = bothModes(subject, "host path", env);
	assert.equal(run.hs.code, 0, run.hs.stderr);
	assert.equal(
		record(run.hs.stderr, "js-host-facts: ").host.binary.value,
		fs.realpathSync(path.join(bin, "node")),
	);
});

test("eval and new Function are controlled separately", async () => {
	const host = resolveHost("node");
	// A runtime refusing only one of them fails that control alone.
	for (const id of ["indirect-eval", "function-constructor"]) {
		const result = await runControls(host, {
			[id]: { outcome: "threw", error_class: "EvalError" },
		});
		assert.equal(result.pass, false, id);
	}
	const both = await runControls(host, {
		"indirect-eval": CONTROL_EXPECTATIONS.node["indirect-eval"],
		"function-constructor": CONTROL_EXPECTATIONS.node["function-constructor"],
	});
	assert.equal(both.pass, true);
	assert.deepEqual(
		both.results.map((r) => JSON.parse(r.observed).evidence),
		[2, 3],
	);
});
