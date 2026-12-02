// Browser-environment tests. They need the pinned chrome-headless-shell:
// set JS_HOST_TEST_BROWSER to the binary that
// browser/fetch-chrome-headless-shell.sh installed. Without it, every test
// here is skipped with that reason.
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { after, test } from "node:test";
import { fileURLToPath } from "node:url";

import {
	abnormal,
	resolveHost,
	runBrowser,
	runControls,
} from "../lib/bridge.mjs";
import { CSP_HEADERS, startSiteServer, writePage } from "../lib/browser.mjs";
import { CONTROL_EXPECTATIONS, evaluateControl } from "../lib/controls.mjs";
import { CLASSIFIER_PHRASES } from "../lib/stderr.mjs";
import { message, record } from "./lines.mjs";
import {
	browserProcesses,
	killGroups,
	killPids,
	orphans,
	settle,
} from "./processes.mjs";

const BROWSER = process.env.JS_HOST_TEST_BROWSER || "";
const SKIP = BROWSER
	? false
	: "set JS_HOST_TEST_BROWSER to the pinned chrome-headless-shell binary";
const ENVS = ["browser-strict-csp", "browser-csp-wasm"];
const DRIVER = path.join(
	path.dirname(path.dirname(fileURLToPath(import.meta.url))),
	"driver.mjs",
);

after(async () => {
	const left = await settle(orphans, 3000);
	killGroups(left);
	const browsers = await settle(() => browserProcesses(BROWSER), 3000);
	killPids(browsers.map((b) => b.pid));
	assert.deepEqual(left, [], "orphaned js-host supervisors");
	assert.deepEqual(browsers, [], "browser processes left running");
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

function browserArgs(subject, env) {
	return ["--subject", subject, "--env", env, "--browser", BROWSER];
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

function tempSubject(t, id, entrySource) {
	const dir = fs.mkdtempSync(path.join(os.tmpdir(), "js-host-subject-"));
	t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
	fs.writeFileSync(path.join(dir, "entry.mjs"), entrySource);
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

// A subject that compiles a WebAssembly module from bytes when it loads.
const WASM_AT_LOAD = `const wasm = new WebAssembly.Module(new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0]));
${describeFor("wasm-at-load")}export function projectJcs() { return { ok: true, bytes: new TextEncoder().encode(String(wasm instanceof WebAssembly.Module)) }; }
`;

for (const env of ENVS) {
	test(`${env}: handshake controls give the pinned results`, {
		skip: SKIP,
	}, () => {
		const r = drive([
			...browserArgs("baseline-jcs", env),
			"--docpresser-handshake",
		]);
		assert.equal(r.code, 0, r.stderr);
		const reply = JSON.parse(r.stdout);
		assert.match(
			reply.engine,
			new RegExp(
				`via js-host ${env} \\(headless-chrome \\d+\\.\\d+\\.\\d+\\.\\d+\\)`,
			),
		);
		const facts = record(r.stderr, "js-host-facts: ");
		assert.equal(facts.environment, env);
		assert.equal(facts.host.csp_header.value, CSP_HEADERS[env]);
		assert.equal(facts.host.runtime.value.name, "headless-chrome");
		assert.equal(facts.host.binary.value, fs.realpathSync(BROWSER));
		assert.equal(facts.load.outcome, "loaded");
		const observed = Object.fromEntries(
			facts.controls.map((c) => [
				c.id,
				{
					pass: c.pass,
					result: JSON.parse(c.observed),
					violations: c.violations,
				},
			]),
		);
		for (const [id, expected] of Object.entries(CONTROL_EXPECTATIONS[env])) {
			assert.equal(
				observed[id].pass,
				true,
				`${id}: ${JSON.stringify(observed[id])}`,
			);
			assert.equal(observed[id].result.outcome, expected.outcome, id);
			assert.deepEqual(
				observed[id].violations.map((v) => [v.directive, v.type, v.blocked]),
				(expected.violations || []).map((v) => [
					v.directive,
					v.type,
					v.blocked,
				]),
				id,
			);
		}
		// The page fetched only its own files.
		assert.deepEqual([...facts.load_probe.requests].sort(), [
			"/case.mjs",
			"/index.html",
			"/input.mjs",
			"/nonce.mjs",
			"/shim.mjs",
			"/subject/entry.mjs",
			"/transport.mjs",
		]);
	});

	test(`${env}: the baseline subject runs`, { skip: SKIP }, () => {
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
			const r = drive(browserArgs("baseline-jcs", env), request(input));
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
}

test("a wasm-compiling subject is refused by policy under strict CSP and runs with wasm-unsafe-eval", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(t, "wasm-at-load", WASM_AT_LOAD);
	let hs = drive([
		...browserArgs(dir, "browser-strict-csp"),
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 0, hs.stderr);
	const load = record(hs.stderr, "js-host-facts: ").load;
	assert.equal(load.outcome, "refused_by_policy");
	assert.equal(load.directive, "script-src");
	assert.equal(load.violation_type, "kWasmEvalViolation");
	assert.equal(load.error_class, "CompileError");
	let r = drive(browserArgs(dir, "browser-strict-csp"), request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	assert.equal(JSON.parse(r.stdout).error_code, "subject_refused_by_policy");
	assert.equal(
		message(r.stderr, "subject refused by policy").detail.violation_type,
		"kWasmEvalViolation",
	);

	hs = drive([
		...browserArgs(dir, "browser-csp-wasm"),
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 0, hs.stderr);
	assert.equal(record(hs.stderr, "js-host-facts: ").load.outcome, "loaded");
	r = drive(browserArgs(dir, "browser-csp-wasm"), request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	assert.equal(JSON.parse(r.stdout).canonical_value, "true");
});

test("a load failure without a policy violation is not refused_by_policy", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"throws-at-load",
		`${describeFor("throws-at-load")}throw new TypeError("plain failure");\n`,
	);
	const hs = drive([
		...browserArgs(dir, "browser-strict-csp"),
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 0, hs.stderr);
	const load = record(hs.stderr, "js-host-facts: ").load;
	assert.equal(load.outcome, "failed");
	assert.equal(load.error_class, "TypeError");
	const r = drive(browserArgs(dir, "browser-strict-csp"), request("[1]"));
	assert.equal(JSON.parse(r.stdout).error_code, "subject_load_failed");
});

test("browser environments take the browser only from an absolute --browser path", (t) => {
	for (const args of [
		["--subject", "baseline-jcs", "--env", "browser-strict-csp"],
		[
			"--subject",
			"baseline-jcs",
			"--env",
			"browser-strict-csp",
			"--browser",
			"chrome-headless-shell",
		],
	]) {
		const r = drive([...args, "--docpresser-handshake"]);
		assert.equal(r.code, 2);
		assert.equal(r.stdout, "");
		assert.match(r.stderr, /need --browser with an absolute path/);
	}
	const notExecutable = path.join(
		fs.mkdtempSync(path.join(os.tmpdir(), "js-host-nobrowser-")),
		"chrome",
	);
	t.after(() =>
		fs.rmSync(path.dirname(notExecutable), { recursive: true, force: true }),
	);
	fs.writeFileSync(notExecutable, "");
	const r = drive([
		"--subject",
		"baseline-jcs",
		"--env",
		"browser-strict-csp",
		"--browser",
		notExecutable,
		"--docpresser-handshake",
	]);
	assert.equal(r.code, 2);
	assert.match(r.stderr, /not an executable file/);
});

function get(port, url) {
	return new Promise((resolve, reject) => {
		const req = http.request(
			{ host: "127.0.0.1", port, path: url, method: "GET" },
			(res) => {
				let body = "";
				res.on("data", (c) => {
					body += c;
				});
				res.on("end", () =>
					resolve({ status: res.statusCode, headers: res.headers, body }),
				);
			},
		);
		req.on("error", reject);
		req.end();
	});
}

test("the site server sends the exact CSP header and serves only the site", async (t) => {
	const root = fs.mkdtempSync(path.join(os.tmpdir(), "js-host-site-"));
	t.after(() => fs.rmSync(root, { recursive: true, force: true }));
	const site = path.join(root, "site");
	fs.mkdirSync(site);
	fs.writeFileSync(path.join(site, "index.html"), "<!doctype html>");
	fs.writeFileSync(path.join(site, "a.mjs"), "export {};");
	fs.writeFileSync(path.join(root, "secret.txt"), "outside");
	fs.symlinkSync(path.join(root, "secret.txt"), path.join(site, "link.mjs"));
	fs.symlinkSync(root, path.join(site, "linkdir"));
	for (const env of ENVS) {
		const server = await startSiteServer(site, CSP_HEADERS[env]);
		try {
			const page = await get(server.port, "/index.html");
			assert.equal(page.status, 200);
			assert.equal(page.headers["content-security-policy"], CSP_HEADERS[env]);
			assert.match(page.headers["content-type"], /^text\/html/);
			const mod = await get(server.port, "/a.mjs");
			assert.equal(mod.headers["content-security-policy"], CSP_HEADERS[env]);
			assert.match(mod.headers["content-type"], /^text\/javascript/);
			for (const url of [
				"/../secret.txt",
				"/%2e%2e/secret.txt",
				"/..%2fsecret.txt",
				"/link.mjs",
				"/linkdir/secret.txt",
				"/missing.mjs",
				"/",
			]) {
				const r = await get(server.port, url);
				assert.equal(r.status, 404, url);
				assert.notEqual(r.body, "outside", url);
			}
			const bad = await get(server.port, "/%");
			assert.equal(bad.status, 400);
			assert.equal(bad.headers["content-security-policy"], CSP_HEADERS[env]);
			assert.equal(server.requests.length, 10);
		} finally {
			await server.close();
		}
	}
	assert.equal(
		CSP_HEADERS["browser-strict-csp"],
		"default-src 'none'; script-src 'self'",
	);
	assert.equal(
		CSP_HEADERS["browser-csp-wasm"],
		"default-src 'none'; script-src 'self' 'wasm-unsafe-eval'",
	);
});

test("browser controls are not vacuous: each wrong expectation fails", {
	skip: SKIP,
}, async () => {
	const host = resolveHost("browser-strict-csp", { browser: BROWSER });
	const strict = CONTROL_EXPECTATIONS["browser-strict-csp"];
	const variants = {
		"wasm expected to run under strict CSP": {
			"wasm-compile": { outcome: "ran", evidence: true },
		},
		"eval refusal attributed to wasm-eval": {
			"eval-function": {
				...strict["eval-function"],
				violations: [
					{
						directive: "script-src",
						type: "kWasmEvalViolation",
						blocked: null,
					},
				],
			},
		},
		"eval refusal without its violation": {
			"eval-function": { ...strict["eval-function"], violations: [] },
		},
		"trivial module expected to cause a violation": {
			"trivial-module": {
				...strict["trivial-module"],
				violations: [
					{ directive: "script-src", type: "kEvalViolation", blocked: null },
				],
			},
		},
		"node:fs failing with another error class": {
			"node-fs-import": {
				...strict["node-fs-import"],
				error_class: "SyntaxError",
			},
		},
	};
	for (const [label, expectations] of Object.entries(variants)) {
		const result = await runControls(host, expectations);
		assert.equal(result.pass, false, label);
	}
	const real = await runControls(host);
	assert.equal(real.pass, true);
});

test("an uncaught exception in the page after the result is a crash, not an answer", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"late-throw",
		`${describeFor("late-throw")}export function projectJcs() { setTimeout(() => { throw new Error("late"); }, 0); return { ok: true, bytes: new TextEncoder().encode("[1]") }; }\n`,
	);
	const r = drive(browserArgs(dir, "browser-strict-csp"), request("[1]"));
	assert.equal(r.stdout, "");
	assert.equal(r.code, 3, r.stderr);
	assert.equal(
		message(r.stderr, "host terminated abnormally").text,
		"host terminated abnormally: uncaught exception in the page",
	);
});

test("subject text cannot put a classifier phrase on stderr from a browser", {
	skip: SKIP,
}, (t) => {
	for (const phrase of CLASSIFIER_PHRASES) {
		const dir = tempSubject(
			t,
			"phrase",
			`${describeFor("phrase")}export function projectJcs() { throw new Error(${JSON.stringify(phrase)}); }\n`,
		);
		const r = drive(browserArgs(dir, "browser-strict-csp"), request("[1]"));
		assert.equal(r.code, 3);
		assert.ok(!r.stderr.toLowerCase().includes(phrase), r.stderr);
	}
});

test("on the deadline the browser tree dies while the driver still waits", {
	skip: SKIP,
}, async (t) => {
	const dir = tempSubject(
		t,
		"hang",
		`${describeFor("hang")}export function projectJcs() { for (;;) {} }\n`,
	);
	const started = Date.now();
	const child = spawn(
		process.execPath,
		[DRIVER, ...browserArgs(dir, "browser-strict-csp")],
		{
			stdio: ["pipe", "pipe", "pipe"],
		},
	);
	t.after(() => killPids([child.pid]));
	let stderr = "";
	child.stderr.on("data", (c) => {
		stderr += c;
	});
	const exited = new Promise((resolve) =>
		child.on("exit", (code) => resolve(code)),
	);
	child.stdin.end(request("[1]", { budgets: { max_wall_ms: 2500 } }));
	assert.ok(
		await settle(
			() => (browserProcesses(BROWSER).length > 0 ? [] : [1]),
			2000,
		).then((l) => l.length === 0),
		"the browser never started",
	);
	// Killed at 2.2 s; the driver waits until about 4.7 s.
	await new Promise((r) => setTimeout(r, 2600));
	assert.deepEqual(
		browserProcesses(BROWSER),
		[],
		"browser processes alive after the deadline",
	);
	assert.equal(
		child.exitCode,
		null,
		"the driver did not wait past the wall time",
	);
	assert.equal(await exited, 124, stderr);
	assert.ok(Date.now() - started < 8000);
});

test("violations reported after the result still reach the control", {
	skip: SKIP,
}, async () => {
	const host = resolveHost("browser-strict-csp", { browser: BROWSER });
	// The control reports first and only then, 100 ms later, triggers an
	// eval refusal; its expectation requires that late violation.
	const late = `const out = globalThis.__jsHost;
out("JSHOST:__NONCE__:" + JSON.stringify({ outcome: "ran", evidence: 1 }));
setTimeout(() => { try { (0, eval)("1"); } catch {} }, 100);
`;
	const result = await runControls(
		host,
		{
			late: {
				outcome: "ran",
				evidence: 1,
				violations: [
					{ directive: "script-src", type: "kEvalViolation", blocked: null },
				],
			},
		},
		{ late },
	);
	assert.equal(result.pass, true, JSON.stringify(result.results));
});

test("a violation forged through the page is not evidence", {
	skip: SKIP,
}, (t) => {
	// The subject knows the run's nonce (nonce.mjs is beside it), reports a
	// fake violation through the result binding, and then fails to load.
	const dir = tempSubject(
		t,
		"forger",
		`import { nonce } from "../nonce.mjs";
globalThis.__jsHost("JSHOSTV:" + nonce + ":" + JSON.stringify({ directive: "script-src", blocked: "wasm-eval", disposition: "enforce" }));
${describeFor("forger")}throw new TypeError("not a policy refusal");
`,
	);
	const hs = drive([
		...browserArgs(dir, "browser-strict-csp"),
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 0, hs.stderr);
	assert.equal(record(hs.stderr, "js-host-facts: ").load.outcome, "failed");
	const r = drive(browserArgs(dir, "browser-strict-csp"), request("[1]"));
	assert.equal(JSON.parse(r.stdout).error_code, "subject_load_failed");
});

test("a suppressed violation event still yields the browser's evidence", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"suppressor",
		`for (const target of [window, document]) {
	target.addEventListener("securitypolicyviolation", (e) => e.stopImmediatePropagation(), true);
}
const wasm = new WebAssembly.Module(new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0]));
${describeFor("suppressor")}export function projectJcs() { return { ok: true, bytes: new Uint8Array([49]) }; }
`,
	);
	const hs = drive([
		...browserArgs(dir, "browser-strict-csp"),
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 0, hs.stderr);
	const load = record(hs.stderr, "js-host-facts: ").load;
	assert.equal(load.outcome, "refused_by_policy");
	assert.equal(load.violation_type, "kWasmEvalViolation");
	const r = drive(browserArgs(dir, "browser-strict-csp"), request("[1]"));
	assert.equal(JSON.parse(r.stdout).error_code, "subject_refused_by_policy");
});

test("a case answered after a policy violation is not recorded as an answer", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"eval-fallback",
		`${describeFor("eval-fallback")}export function projectJcs() {
	try { (0, eval)("1"); } catch {}
	return { ok: true, bytes: new Uint8Array([49]) };
}
`,
	);
	const r = drive(browserArgs(dir, "browser-strict-csp"), request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	const resp = JSON.parse(r.stdout);
	assert.equal(resp.status, "unsupported");
	assert.equal(resp.error_code, "policy_violation");
	const violations = JSON.parse(
		message(r.stderr, "policy violation during the case").detail.violations,
	);
	assert.deepEqual(
		violations.map((v) => [v.directive, v.type]),
		[["script-src", "kEvalViolation"]],
	);
});

test("a browser that exits before the page finishes is a crash, not a timeout", (t) => {
	const r = drive(
		[
			"--subject",
			"baseline-jcs",
			"--env",
			"browser-strict-csp",
			"--browser",
			"/bin/echo",
		],
		request("[1]"),
	);
	assert.equal(r.stdout, "");
	assert.equal(r.code, 3, r.stderr);
	assert.equal(
		message(r.stderr, "host terminated abnormally").text,
		"host terminated abnormally: the browser ended before the page finished",
	);
	const hs = drive([
		"--subject",
		"baseline-jcs",
		"--env",
		"browser-strict-csp",
		"--browser",
		"/bin/echo",
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 2);
	const facts = record(hs.stderr, "js-host-facts: ");
	assert.ok(facts.controls.every((c) => !c.pass && c.host.timed_out === false));
});

test("a control page with an uncaught exception fails", {
	skip: SKIP,
}, async () => {
	const host = resolveHost("browser-strict-csp", { browser: BROWSER });
	const throwing = `const out = globalThis.__jsHost;
out("JSHOST:__NONCE__:" + JSON.stringify({ outcome: "ran", evidence: 1 }));
setTimeout(() => { throw new Error("late"); }, 0);
`;
	const result = await runControls(
		host,
		{ throwing: { outcome: "ran", evidence: 1 } },
		{ throwing },
	);
	assert.equal(result.pass, false);
	assert.match(result.results[0].reason, /uncaught exception/);
});

test("the facts record the command each browser run started", {
	skip: SKIP,
}, () => {
	const r = drive([
		...browserArgs("baseline-jcs", "browser-strict-csp"),
		"--docpresser-handshake",
	]);
	assert.equal(r.code, 0, r.stderr);
	const facts = record(r.stderr, "js-host-facts: ");
	for (const argv of [
		facts.load_probe.host.argv,
		...facts.controls.map((c) => c.host.argv),
	]) {
		assert.equal(argv[0], fs.realpathSync(BROWSER));
		assert.ok(argv.includes("--remote-debugging-pipe"));
		assert.ok(argv.some((a) => a.startsWith("--user-data-dir=")));
		assert.equal(argv.at(-1), "about:blank");
	}
});

// pageSite writes one page per entry of sources under workDir/site/<path>.
function pageSite(t, sources) {
	const work = fs.mkdtempSync(path.join(os.tmpdir(), "js-host-pages-"));
	t.after(() => fs.rmSync(work, { recursive: true, force: true }));
	const site = path.join(work, "site");
	fs.mkdirSync(site);
	const pages = sources.map((source, index) => {
		const nonce = `${index}`.padStart(32, "0");
		const dir = sources.length === 1 ? site : path.join(site, `p${index}`);
		fs.mkdirSync(dir, { recursive: true });
		writePage(dir, "page.mjs", nonce);
		fs.writeFileSync(path.join(dir, "page.mjs"), source(nonce));
		return { path: sources.length === 1 ? "" : `p${index}`, nonce };
	});
	return { work, pages };
}

const report = (nonce) =>
	`globalThis.__jsHost("JSHOST:${nonce}:" + JSON.stringify({ ok: true }));`;

test("a result shortly before the result deadline is answered, however the page ends", {
	skip: SKIP,
}, async (t) => {
	const host = resolveHost("browser-strict-csp", { browser: BROWSER });
	const deadline = 4000;
	// The page answers 80 ms before the result deadline (the run's deadline
	// minus the 250 ms settle window) and then never yields again, so closing
	// it is slow; the answer must stand, not turn into a timeout.
	const target = Date.now() + deadline - 250 - 80;
	const { work, pages } = pageSite(t, [
		(nonce) =>
			`const target = ${target};\nwhile (Date.now() < target) {}\n${report(nonce)}\nfor (;;) {}\n`,
	]);
	const [observed] = await runBrowser(host, work, pages, deadline);
	assert.equal(observed.timedOut, false);
	assert.equal(observed.results.length, 1);
	assert.equal(abnormal(observed), null);
});

test("a page that finished is not timed out when a later page times out", {
	skip: SKIP,
}, async (t) => {
	const host = resolveHost("browser-strict-csp", { browser: BROWSER });
	const { work, pages } = pageSite(t, [
		(nonce) => `${report(nonce)}\n`,
		() => "// never reports\n",
	]);
	const [first, second] = await runBrowser(host, work, pages, 3000);
	assert.equal(first.timedOut, false);
	assert.equal(first.results.length, 1);
	assert.equal(abnormal(first), null);
	assert.equal(second.timedOut, true);
	assert.equal(abnormal(second).reason, "deadline exceeded");
});

test("a policy violation inside a subject's worker is recorded", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"worker-eval",
		`${describeFor("worker-eval")}export async function projectJcs() {
	const worker = new Worker(new URL("./worker.mjs", import.meta.url), { type: "module" });
	const reply = await new Promise((resolve) => { worker.onmessage = (e) => resolve(e.data); });
	return { ok: true, bytes: new TextEncoder().encode(JSON.stringify(reply)) };
}
`,
	);
	fs.writeFileSync(
		path.join(dir, "worker.mjs"),
		`let reply; try { reply = (0, eval)("1 + 1"); } catch (e) { reply = e.name; } postMessage(reply);\n`,
	);
	const r = drive(browserArgs(dir, "browser-strict-csp"), request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	assert.equal(JSON.parse(r.stdout).error_code, "policy_violation");
	const violations = JSON.parse(
		message(r.stderr, "policy violation during the case").detail.violations,
	);
	assert.deepEqual(
		violations.map((v) => [v.directive, v.type]),
		[["script-src", "kEvalViolation"]],
	);
});

test("an uncaught exception inside a subject's worker makes the case abnormal", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"worker-throw",
		`${describeFor("worker-throw")}export async function projectJcs() {
	const worker = new Worker(new URL("./worker.mjs", import.meta.url), { type: "module" });
	await new Promise((resolve) => { worker.onerror = () => resolve(); setTimeout(resolve, 500); });
	return { ok: true, bytes: new Uint8Array([49]) };
}
`,
	);
	fs.writeFileSync(
		path.join(dir, "worker.mjs"),
		`throw new Error("worker failure");\n`,
	);
	const r = drive(browserArgs(dir, "browser-strict-csp"), request("[1]"));
	assert.equal(r.stdout, "");
	assert.equal(r.code, 3, r.stderr);
	assert.equal(
		message(r.stderr, "host terminated abnormally").text,
		"host terminated abnormally: uncaught exception in the page",
	);
});

test("abnormal() names the most specific reason first", () => {
	assert.equal(
		abnormal({ status: null, incomplete: true }).reason,
		"the browser ended before the page finished",
	);
	assert.equal(
		abnormal({
			status: { exit_code: 0, signal: null },
			timedOut: true,
			incomplete: true,
		}).reason,
		"deadline exceeded",
	);
	assert.equal(abnormal({ status: null, settled: true }), null);
	assert.equal(
		abnormal({ status: null }).reason,
		"no exit status from the host supervisor",
	);
	assert.equal(
		abnormal({ status: { exit_code: 0, signal: null }, crashed: true }).reason,
		"the page crashed",
	);
});

// caseViolations runs one case under strict CSP and returns its answer and the
// violations it recorded.
function strictCase(dir) {
	const r = drive(browserArgs(dir, "browser-strict-csp"), request("[1]"));
	assert.equal(r.code, 0, r.stderr);
	const resp = JSON.parse(r.stdout);
	const line = r.stderr
		.split("\n")
		.find((l) => l.startsWith("js-host: policy violation during the case"));
	const violations = line
		? JSON.parse(
				message(r.stderr, "policy violation during the case").detail.violations,
			)
		: [];
	return { resp, violations };
}

test("a policy violation inside a subject's SharedWorker is recorded", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"shared-worker-eval",
		`${describeFor("shared-worker-eval")}export async function projectJcs() {
	const worker = new SharedWorker(new URL("./shared.mjs", import.meta.url), { type: "module" });
	const reply = await new Promise((resolve) => { worker.port.onmessage = (e) => resolve(e.data); worker.port.start(); });
	return { ok: true, bytes: new TextEncoder().encode(JSON.stringify(reply)) };
}
`,
	);
	fs.writeFileSync(
		path.join(dir, "shared.mjs"),
		`onconnect = (e) => { let reply; try { reply = (0, eval)("1 + 1"); } catch (x) { reply = x.name; } e.ports[0].postMessage(reply); };\n`,
	);
	const { resp, violations } = strictCase(dir);
	assert.equal(resp.error_code, "policy_violation");
	assert.deepEqual(
		violations.map((v) => [v.directive, v.type]),
		[["script-src", "kEvalViolation"]],
	);
});

test("a service worker is refused and recorded", { skip: SKIP }, (t) => {
	const dir = tempSubject(
		t,
		"service-worker",
		`${describeFor("service-worker")}export function projectJcs() {
	navigator.serviceWorker.register(new URL("./sw.js", import.meta.url)).catch(() => {});
	return { ok: true, bytes: new Uint8Array([49]) };
}
`,
	);
	fs.writeFileSync(
		path.join(dir, "sw.js"),
		`self.addEventListener("install", () => {});\n`,
	);
	const { resp, violations } = strictCase(dir);
	assert.equal(resp.error_code, "policy_violation");
	assert.deepEqual(
		violations.map((v) => v.type),
		["ServiceWorkerRefused"],
	);
	assert.match(violations[0].blocked, /\/subject\/sw\.js$/);
});

test("a policy violation inside a srcdoc iframe is recorded", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"iframe-eval",
		`${describeFor("iframe-eval")}export async function projectJcs() {
	const frame = document.createElement("iframe");
	frame.srcdoc = "<script src='" + new URL("./frame.js", import.meta.url) + "'></scr" + "ipt>";
	document.body.append(frame);
	await new Promise((resolve) => frame.addEventListener("load", resolve));
	return { ok: true, bytes: new Uint8Array([49]) };
}
`,
	);
	fs.writeFileSync(
		path.join(dir, "frame.js"),
		`try { (0, eval)("1 + 1"); } catch {}\n`,
	);
	const { resp, violations } = strictCase(dir);
	assert.equal(resp.error_code, "policy_violation");
	assert.deepEqual(
		violations.map((v) => [v.directive, v.type]),
		[["script-src", "kEvalViolation"]],
	);
});

test("a target started during the settle window is observed for a full window", {
	skip: SKIP,
}, (t) => {
	// The subject answers, starts a worker 150 ms later, and the worker tries
	// eval 200 ms after it starts: past the first window, inside the extended one.
	const dir = tempSubject(
		t,
		"late-worker",
		`${describeFor("late-worker")}export function projectJcs() {
	setTimeout(() => new Worker(new URL("./late.mjs", import.meta.url), { type: "module" }), 150);
	return { ok: true, bytes: new Uint8Array([49]) };
}
`,
	);
	fs.writeFileSync(
		path.join(dir, "late.mjs"),
		`setTimeout(() => { try { (0, eval)("1"); } catch {} }, 200);\n`,
	);
	const { resp, violations } = strictCase(dir);
	assert.equal(resp.error_code, "policy_violation");
	assert.deepEqual(
		violations.map((v) => v.type),
		["kEvalViolation"],
	);
});

test("a control that starts another target fails", { skip: SKIP }, async () => {
	const host = resolveHost("browser-strict-csp", { browser: BROWSER });
	const spawning = `const out = globalThis.__jsHost;
new Worker(new URL("./control.mjs", import.meta.url), { type: "module" });
out("JSHOST:__NONCE__:" + JSON.stringify({ outcome: "ran", evidence: 1 }));
`;
	const result = await runControls(
		host,
		{ spawning: { outcome: "ran", evidence: 1 } },
		{ spawning },
	);
	assert.equal(result.pass, false);
	assert.match(
		result.results[0].reason,
		/unexpected targets in the control browser: worker/,
	);
});

test("a control fails on a browser protocol failure", () => {
	const observed = {
		status: null,
		settled: true,
		results: [{ outcome: "ran", evidence: 42 }],
		malformed: 0,
		violations: [],
		exceptions: 0,
		protocolError: "protocol pipe closed",
	};
	const verdict = evaluateControl({ outcome: "ran", evidence: 42 }, observed);
	assert.equal(verdict.pass, false);
	assert.match(verdict.reason, /protocol failure/);
	assert.equal(
		evaluateControl(
			{ outcome: "ran", evidence: 42 },
			{ ...observed, protocolError: null },
		).pass,
		true,
	);
});

test("a worker chain that outlasts the deadline still ends as policy_violation, not a timeout", {
	skip: SKIP,
}, (t) => {
	const dir = tempSubject(
		t,
		"worker-chain",
		`${describeFor("worker-chain")}export function projectJcs() {
	setInterval(() => new Worker(new URL("./evaluates.mjs", import.meta.url), { type: "module" }), 200);
	return { ok: true, bytes: new Uint8Array([49]) };
}
`,
	);
	fs.writeFileSync(
		path.join(dir, "evaluates.mjs"),
		`try { (0, eval)("1"); } catch {}\n`,
	);
	const r = drive(
		browserArgs(dir, "browser-strict-csp"),
		request("[1]", { budgets: { max_wall_ms: 3000 } }),
	);
	assert.equal(r.code, 0, r.stderr);
	assert.equal(JSON.parse(r.stdout).error_code, "policy_violation");
	const violations = JSON.parse(
		message(r.stderr, "policy violation during the case").detail.violations,
	);
	assert.ok(violations.length >= 2, JSON.stringify(violations));
	assert.ok(violations.every((v) => v.type === "kEvalViolation"));
});

test("a target resumed just before the deadline closes the window there, not a timeout", {
	skip: SKIP,
}, async (t) => {
	const host = resolveHost("browser-strict-csp", { browser: BROWSER });
	const deadline = 4000;
	// Answer 60 ms before the result deadline, then start a worker 100 ms later:
	// its full window would end after the run's deadline.
	const target = Date.now() + deadline - 250 - 60;
	const { work, pages } = pageSite(t, [
		(nonce) =>
			`const target = ${target};\nwhile (Date.now() < target) {}\n${report(nonce)}\nsetTimeout(() => new Worker(new URL("./evaluates.mjs", import.meta.url), { type: "module" }), 100);\n`,
	]);
	fs.writeFileSync(
		path.join(work, "site", "evaluates.mjs"),
		`try { (0, eval)("1"); } catch {}\n`,
	);
	const [observed] = await runBrowser(host, work, pages, deadline);
	assert.equal(observed.timedOut, false);
	assert.equal(observed.settled, true);
	assert.equal(abnormal(observed), null);
	assert.deepEqual(
		observed.violations.map((v) => v.type),
		["kEvalViolation"],
	);
});
