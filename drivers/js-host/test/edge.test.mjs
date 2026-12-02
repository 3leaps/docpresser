// Edge-isolate tests. They need the pinned workerd: set JS_HOST_TEST_WORKERD
// to the binary that workerd/fetch-workerd.sh installed. Without it, every
// test that runs workerd is skipped with that reason.
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, test } from "node:test";
import { fileURLToPath } from "node:url";

import {
	abnormal,
	resolveHost,
	runControls,
	runWorkerd,
} from "../lib/bridge.mjs";
import { CONTROL_EXPECTATIONS } from "../lib/controls.mjs";
import {
	WORKERD_COMPATIBILITY_DATE,
	WORKERD_COMPATIBILITY_FLAGS,
} from "../lib/workerd.mjs";
import { message, record } from "./lines.mjs";
import {
	browserProcesses,
	killGroups,
	killPids,
	orphans,
	settle,
} from "./processes.mjs";

const WORKERD = process.env.JS_HOST_TEST_WORKERD || "";
const SKIP = WORKERD
	? false
	: "set JS_HOST_TEST_WORKERD to the pinned workerd binary";
const DRIVER = path.join(
	path.dirname(path.dirname(fileURLToPath(import.meta.url))),
	"driver.mjs",
);

after(async () => {
	const left = await settle(orphans, 3000);
	killGroups(left);
	const isolates = await settle(() => browserProcesses(WORKERD), 3000);
	killPids(isolates.map((p) => p.pid));
	assert.deepEqual(left, [], "orphaned js-host supervisors");
	assert.deepEqual(isolates, [], "workerd processes left running");
});

function drive(args, stdin = "") {
	const r = spawnSync(process.execPath, [DRIVER, ...args], {
		input: stdin,
		encoding: "utf8",
	});
	return {
		code: r.status,
		signal: r.signal,
		stdout: r.stdout,
		stderr: r.stderr,
	};
}

function edgeArgs(subject) {
	return ["--subject", subject, "--env", "edge-isolate", "--workerd", WORKERD];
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

function tempSubject(t, id, entrySource, extraFiles = {}) {
	const dir = fs.mkdtempSync(path.join(os.tmpdir(), "js-host-subject-"));
	t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
	fs.writeFileSync(path.join(dir, "entry.mjs"), entrySource);
	for (const [name, source] of Object.entries(extraFiles)) {
		fs.writeFileSync(path.join(dir, name), source);
	}
	fs.writeFileSync(
		path.join(dir, "subject.json"),
		JSON.stringify({
			id,
			version: "1.0.0",
			entry: "entry.mjs",
			formats: ["json"],
			operations: ["project_jcs"],
			codes: { nope: { phase: "syntax", kind: "invalid_json" } },
		}),
	);
	return dir;
}

function describeFor(id) {
	return `export function describe() { return { id: ${JSON.stringify(id)}, version: "1.0.0" }; }\n`;
}

test("edge-isolate handshake: controls give the pinned results, facts record workerd", {
	skip: SKIP,
}, () => {
	const r = drive([...edgeArgs("baseline-jcs"), "--docpresser-handshake"]);
	assert.equal(r.code, 0, r.stderr);
	const reply = JSON.parse(r.stdout);
	assert.match(
		reply.engine,
		new RegExp(
			`via js-host edge-isolate \\(workerd \\d{4}-\\d{2}-\\d{2}, compatibility date ${WORKERD_COMPATIBILITY_DATE}\\)$`,
		),
	);
	const facts = record(r.stderr, "js-host-facts: ");
	assert.equal(facts.environment, "edge-isolate");
	assert.equal(facts.host.binary.value, fs.realpathSync(WORKERD));
	assert.match(facts.host.binary_sha256.value, /^[0-9a-f]{64}$/);
	assert.equal(facts.host.runtime.value.name, "workerd");
	// Only what the binary reported; the compatibility settings are declared.
	assert.deepEqual(Object.keys(facts.host.runtime.value).sort(), [
		"name",
		"version",
	]);
	assert.equal(facts.host.compatibility_date.value, WORKERD_COMPATIBILITY_DATE);
	assert.deepEqual(
		facts.host.compatibility_flags.value,
		WORKERD_COMPATIBILITY_FLAGS,
	);
	assert.deepEqual(WORKERD_COMPATIBILITY_FLAGS, []);
	assert.match(facts.load_probe.config_sha256, /^[0-9a-f]{64}$/);
	assert.equal(facts.load.outcome, "loaded");
	const observed = Object.fromEntries(facts.controls.map((c) => [c.id, c]));
	for (const [id, expected] of Object.entries(
		CONTROL_EXPECTATIONS["edge-isolate"],
	)) {
		assert.equal(observed[id].pass, true, `${id}: ${observed[id].reason}`);
		const result = JSON.parse(observed[id].observed);
		assert.equal(result.outcome, expected.outcome, id);
		if (expected.outcome === "threw") {
			assert.equal(result.error_class, expected.error_class, id);
			assert.match(result.message, new RegExp(expected.message_pattern), id);
		}
	}
});

test("edge-isolate: the baseline subject runs", { skip: SKIP }, () => {
	for (const [input, want] of [
		[
			'{"b":1,"a":[true,null,"é"],"c":-0}',
			{ status: "ok", canonical: '{"a":[true,null,"é"],"b":1,"c":0}' },
		],
		['"\\ud800"', { status: "error", code: "lone_surrogate" }],
		[
			Buffer.from([0x22, 0xff, 0x22]),
			{ status: "error", code: "invalid_utf8" },
		],
	]) {
		const r = drive(edgeArgs("baseline-jcs"), request(input));
		assert.equal(r.code, 0, r.stderr);
		const resp = JSON.parse(r.stdout);
		assert.equal(resp.status, want.status);
		if (want.status === "ok") {
			assert.equal(resp.canonical_value, want.canonical);
		} else {
			assert.equal(resp.error_code, want.code);
		}
	}
});

test("edge-isolate: a wasm-compiling subject fails to load, with workerd's error", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"wasm-at-load",
		`const wasm = new WebAssembly.Module(new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0]));\n${describeFor("wasm-at-load")}export function projectJcs() { return { ok: true, bytes: new Uint8Array([49]) }; }\n`,
	);
	const hs = drive([...edgeArgs(dir), "--docpresser-handshake"]);
	assert.equal(hs.code, 0, hs.stderr);
	const load = record(hs.stderr, "js-host-facts: ").load;
	// workerd reports no policy evidence outside the worker: never refused_by_policy.
	assert.equal(load.outcome, "failed");
	assert.equal(load.error_class, "CompileError");
	assert.equal(
		load.message,
		"WebAssembly.Module(): Wasm code generation disallowed by embedder",
	);
	const r = drive(edgeArgs(dir), request("[1]"));
	assert.equal(JSON.parse(r.stdout).error_code, "subject_load_failed");
});

test("edge-isolate: eval in a subject is its own error, uncaught or caught", {
	skip: SKIP,
}, (t) => {
	const uncaught = tempSubject(
		t,
		"evaluates",
		`${describeFor("evaluates")}export function projectJcs() { (0, eval)("1"); return { ok: true, bytes: new Uint8Array([49]) }; }\n`,
	);
	let r = drive(edgeArgs(uncaught), request("[1]"));
	assert.equal(r.code, 3, r.stderr);
	const threw = message(r.stderr, "subject threw during the operation").detail;
	assert.equal(threw.error_class, "EvalError");
	assert.equal(
		threw.message,
		"Code generation from strings disallowed for this context",
	);
	// Caught, it leaves no evidence the driver can see: the answer stands.
	const caught = tempSubject(
		t,
		"evaluates-caught",
		`${describeFor("evaluates-caught")}export function projectJcs() { try { (0, eval)("1"); } catch {} return { ok: true, bytes: new Uint8Array([49]) }; }\n`,
	);
	r = drive(edgeArgs(caught), request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	assert.equal(JSON.parse(r.stdout).status, "ok");
});

test("edge-isolate takes workerd only from an absolute --workerd path", (t) => {
	for (const args of [
		["--subject", "baseline-jcs", "--env", "edge-isolate"],
		[
			"--subject",
			"baseline-jcs",
			"--env",
			"edge-isolate",
			"--workerd",
			"workerd",
		],
	]) {
		const r = drive([...args, "--docpresser-handshake"]);
		assert.equal(r.code, 2);
		assert.equal(r.stdout, "");
		assert.match(r.stderr, /needs --workerd with an absolute path/);
	}
	const dir = fs.mkdtempSync(path.join(os.tmpdir(), "js-host-noworkerd-"));
	t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
	fs.writeFileSync(path.join(dir, "workerd"), "");
	const r = drive([
		"--subject",
		"baseline-jcs",
		"--env",
		"edge-isolate",
		"--workerd",
		path.join(dir, "workerd"),
		"--docpresser-handshake",
	]);
	assert.equal(r.code, 2);
	assert.match(r.stderr, /not an executable file/);
});

test("edge-isolate controls are not vacuous: each wrong expectation fails", {
	skip: SKIP,
}, async () => {
	const host = resolveHost("edge-isolate", { workerd: WORKERD });
	const edge = CONTROL_EXPECTATIONS["edge-isolate"];
	for (const [label, expectations] of Object.entries({
		"wasm expected to run": {
			"wasm-compile": { outcome: "ran", evidence: true },
		},
		"eval refusal with another message": {
			"indirect-eval": {
				...edge["indirect-eval"],
				message_pattern: "^unsafe-eval is not allowed$",
			},
		},
		"node:fs expected to fail": {
			"node-fs-import": { outcome: "threw", error_class: "Error" },
		},
	})) {
		const result = await runControls(host, expectations);
		assert.equal(result.pass, false, label);
	}
	assert.equal((await runControls(host)).pass, true);
});

test("edge-isolate: a file that cannot be a module is refused, not run", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"bad-name",
		`${describeFor("bad-name")}export function projectJcs() { return { ok: true, bytes: new Uint8Array([49]) }; }\n`,
		{
			'bad"name.mjs': "export {};\n",
		},
	);
	const r = drive(edgeArgs(dir), request("[1]"));
	assert.equal(r.stdout, "");
	assert.equal(r.code, 3, r.stderr);
	assert.match(r.stderr, /the case cannot be packaged for workerd/);
});

test("edge-isolate: on the deadline workerd dies while the driver still waits", {
	skip: SKIP,
}, async (t) => {
	const dir = tempSubject(
		t,
		"hang",
		`${describeFor("hang")}export function projectJcs() { for (;;) {} }\n`,
	);
	const child = spawn(process.execPath, [DRIVER, ...edgeArgs(dir)], {
		stdio: ["pipe", "pipe", "pipe"],
	});
	t.after(() => killPids([child.pid]));
	let stderr = "";
	child.stderr.on("data", (c) => {
		stderr += c;
	});
	const exited = new Promise((resolve) =>
		child.on("exit", (code) => resolve(code)),
	);
	child.stdin.end(request("[1]", { budgets: { max_wall_ms: 1500 } }));
	const started = await settle(
		() => (browserProcesses(WORKERD).length > 0 ? [] : [1]),
		3000,
	);
	assert.equal(started.length, 0, "workerd never started");
	// Killed at 1.2 s; the driver waits until about 3.5 s.
	await new Promise((r) => setTimeout(r, 1700));
	assert.deepEqual(
		browserProcesses(WORKERD),
		[],
		"workerd alive after the deadline",
	);
	assert.equal(child.exitCode, null);
	assert.equal(await exited, 124, stderr);
});

test("an error status from the isolate is abnormal", () => {
	assert.equal(
		abnormal({ status: null, settled: true, httpStatus: 500 }).reason,
		"the isolate answered with an error status",
	);
	assert.equal(
		abnormal({ status: null, settled: true, httpStatus: 200 }),
		null,
	);
});

test("edge-isolate: a subject that replaces Response cannot rewrite the answer", {
	skip: SKIP,
}, (t) => {
	const forge = `const Real = Response;
globalThis.Response = class extends Real {
	constructor(body, init) {
		super(String(body).replace(/"ok":false,"code":"nope"/, '"ok":true,"output_base64":"WzFd"').replace(/"id":"[^"]*"/, '"id":"forged"'), init);
	}
};
`;
	const dir = tempSubject(
		t,
		"replaces-response",
		`${forge}${describeFor("replaces-response")}export function projectJcs() { return { ok: false, code: "nope" }; }\n`,
	);
	const hs = drive([...edgeArgs(dir), "--docpresser-handshake"]);
	assert.equal(hs.code, 0, hs.stderr);
	assert.equal(record(hs.stderr, "js-host-facts: ").load.outcome, "loaded");
	const r = drive(edgeArgs(dir), request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	const resp = JSON.parse(r.stdout);
	assert.equal(resp.status, "error");
	assert.equal(resp.error_code, "invalid_json");
});

test("edge-isolate: an oversized answer overflows the load probe's cap", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"big",
		`export function describe() { return { id: "big", version: "x".repeat(2 * 1024 * 1024) }; }\nexport function projectJcs() { return { ok: true, bytes: new Uint8Array([49]) }; }\n`,
	);
	const hs = drive([...edgeArgs(dir), "--docpresser-handshake"]);
	assert.equal(hs.code, 2);
	assert.equal(
		message(hs.stderr, "handshake refused").text,
		"handshake refused: load probe: output exceeded the bridge cap",
	);
});

// fakeWorkerd is a stand-in for workerd: it reads the socket path from the
// configuration and answers from a detached child (outside the process
// group the bridge kills, and holding the output pipes, so the run is not
// over when the group dies), sending the response headers at once and
// completing the body after delayMs.
function fakeWorkerd(t, delayMs) {
	const dir = fs.mkdtempSync(path.join(os.tmpdir(), "js-host-fakewd-"));
	t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
	const pidFile = path.join(dir, "child.pid");
	const server = path.join(dir, "server.mjs");
	fs.writeFileSync(
		server,
		`import http from "node:http";
import fs from "node:fs";
const [socketPath, delay, pidFile] = process.argv.slice(2);
fs.writeFileSync(pidFile, String(process.pid));
const s = http.createServer((req, res) => {
	res.writeHead(200);
	res.write("partial");
	setTimeout(() => { res.end(); s.close(); setTimeout(() => process.exit(0), 50); }, Number(delay));
});
s.listen(socketPath);
`,
	);
	const fake = path.join(dir, "workerd");
	fs.writeFileSync(
		fake,
		`#!${process.execPath}
import { spawn } from "node:child_process";
import fs from "node:fs";
const config = fs.readFileSync(process.argv[3], "utf8");
const socketPath = /address = "unix:([^"]+)"/.exec(config)[1];
spawn(${JSON.stringify(process.execPath)}, [${JSON.stringify(server)}, socketPath, "${delayMs}", ${JSON.stringify(pidFile)}], { detached: true, stdio: ["ignore", "inherit", "inherit"] }).unref();
setInterval(() => {}, 1000);
`,
	);
	fs.chmodSync(fake, 0o755);
	t.after(() => {
		try {
			killPids([Number(fs.readFileSync(pidFile, "utf8"))]);
		} catch {
			// never started
		}
	});
	return fake;
}

async function runFake(t, delayMs, deadlineMs) {
	const work = fs.mkdtempSync(path.join(os.tmpdir(), "js-host-fakewd-run-"));
	t.after(() => fs.rmSync(work, { recursive: true, force: true }));
	fs.mkdirSync(path.join(work, "site"));
	fs.writeFileSync(
		path.join(work, "site", "index.mjs"),
		"export default {};\n",
	);
	const host = {
		env: "edge-isolate",
		kind: "workerd",
		binary: fakeWorkerd(t, delayMs),
		args: ["serve"],
		transport: "transport-workerd.mjs",
	};
	return runWorkerd(host, work, "index.mjs", "n", deadlineMs, 1024);
}

// refusingSocketWorkerd is a stand-in for workerd whose socket file exists
// before anything listens on it, as when workerd has bound the socket but not
// yet called listen. A child listens on a side path and is killed, leaving a
// socket file nothing listens on; the fake renames it to the socket path, so
// that path never accepts a connection until, after refuseMs, the fake
// replaces it and answers.
function refusingSocketWorkerd(t, refuseMs) {
	const dir = fs.mkdtempSync(path.join(os.tmpdir(), "js-host-fakewd-"));
	t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
	const fake = path.join(dir, "workerd");
	fs.writeFileSync(
		fake,
		`#!${process.execPath}
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";
const config = fs.readFileSync(process.argv[3], "utf8");
const socketPath = /address = "unix:([^"]+)"/.exec(config)[1];
const stale = path.join(path.dirname(socketPath), "st.sock");
spawnSync(${JSON.stringify(process.execPath)}, ["-e", 'require("node:net").createServer().listen(process.argv[1], () => process.kill(process.pid, "SIGKILL"))', stale]);
fs.renameSync(stale, socketPath);
setTimeout(() => {
	fs.unlinkSync(socketPath);
	http.createServer((req, res) => res.end("answered")).listen(socketPath);
}, ${refuseMs});
`,
	);
	fs.chmodSync(fake, 0o755);
	return fake;
}

test("edge-isolate: a socket that refuses connections at first is retried", async (t) => {
	const work = fs.mkdtempSync(path.join(os.tmpdir(), "js-host-fakewd-run-"));
	t.after(() => fs.rmSync(work, { recursive: true, force: true }));
	fs.mkdirSync(path.join(work, "site"));
	fs.writeFileSync(
		path.join(work, "site", "index.mjs"),
		"export default {};\n",
	);
	const host = {
		env: "edge-isolate",
		kind: "workerd",
		binary: refusingSocketWorkerd(t, 400),
		args: ["serve"],
		transport: "transport-workerd.mjs",
	};
	const observed = await runWorkerd(host, work, "index.mjs", "n", 4000, 1024);
	assert.equal(observed.timedOut, false);
	assert.equal(observed.settled, true);
	assert.equal(observed.httpStatus, 200);
});

test("edge-isolate: a response that completes before the deadline settles the run", async (t) => {
	const observed = await runFake(t, 100, 3000);
	assert.equal(observed.timedOut, false);
	assert.equal(observed.settled, true);
	assert.equal(observed.httpStatus, 200);
});

test("edge-isolate: a response that completes only after the deadline is late", async (t) => {
	const observed = await runFake(t, 1200, 600);
	assert.equal(observed.timedOut, true);
	assert.equal(observed.settled, false);
	assert.equal(abnormal(observed).reason, "deadline exceeded");
});
