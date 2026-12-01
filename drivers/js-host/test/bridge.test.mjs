// Offline tests for the js-host driver. Runtimes that are not installed are
// skipped and reported as skipped; node is always present.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, test } from "node:test";
import { fileURLToPath } from "node:url";

import {
	handshake,
	loadSubject,
	resolveBinary,
	resolveHost,
	runControls,
} from "../lib/bridge.mjs";
import { CONTROL_EXPECTATIONS, CONTROL_SOURCES } from "../lib/controls.mjs";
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
const RUNTIMES = ["node", "deno", "bun"];

function available(env) {
	return resolveBinary(env) !== null;
}

function drive(args, stdin = "") {
	const r = spawnSync(process.execPath, [DRIVER, ...args], {
		input: stdin,
		encoding: "utf8",
	});
	return { code: r.status, stdout: r.stdout, stderr: r.stderr };
}

function facts(stderr) {
	return record(stderr, "js-host-facts: ");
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

function sha256(text) {
	return crypto
		.createHash("sha256")
		.update(Buffer.from(text, "utf8"))
		.digest("hex");
}

// tempSubject writes a throwaway subject adapter and returns its directory.
function tempSubject(t, entrySource, manifest = {}) {
	const dir = fs.mkdtempSync(path.join(os.tmpdir(), "js-host-subject-"));
	t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
	fs.writeFileSync(path.join(dir, "entry.mjs"), entrySource);
	fs.writeFileSync(
		path.join(dir, "subject.json"),
		JSON.stringify({
			id: "test-subject",
			version: "1.0.0",
			entry: "entry.mjs",
			formats: ["json"],
			operations: ["project_jcs"],
			codes: { nope: { phase: "syntax", kind: "invalid_json" } },
			...manifest,
		}),
	);
	return dir;
}

const DESCRIBE = `export function describe() { return { id: "test-subject", version: "1.0.0" }; }\n`;

for (const env of RUNTIMES) {
	test(`handshake under ${env}: controls pass and the subject loads`, {
		skip: !available(env) && `${env} not installed`,
	}, () => {
		const r = drive([
			"--subject",
			"baseline-jcs",
			"--env",
			env,
			"--docpresser-handshake",
		]);
		assert.equal(r.code, 0, r.stderr);
		const reply = JSON.parse(r.stdout);
		assert.deepEqual(Object.keys(reply).sort(), [
			"engine",
			"formats",
			"language",
			"operations",
			"subject",
			"subject_version",
			"version",
		]);
		assert.equal(reply.subject, "baseline-jcs");
		assert.match(reply.engine, new RegExp(`via js-host ${env} \\(${env} `));
		const f = facts(r.stderr);
		assert.equal(f.environment, env);
		assert.equal(f.load.outcome, "loaded");
		assert.equal(f.host.runtime.value.name, env);
		assert.match(f.host.binary_sha256.value, /^[0-9a-f]{64}$/);
		assert.deepEqual(
			f.controls.map((c) => [c.id, c.pass]),
			Object.keys(CONTROL_EXPECTATIONS[env]).map((id) => [id, true]),
		);
	});

	const cases = [
		// RFC 8785 section 3.2.2 example.
		[
			'{"numbers":[333333333.33333329,1E30,4.50,2e-3,0.000000000000000000000000001],"string":"\\u20ac$\\u000F\\u000aA\'\\u0042\\u0022\\u005c\\\\\\"\\/","literals":[null,true,false]}',
			{
				status: "ok",
				canonical:
					'{"literals":[null,true,false],"numbers":[333333333.3333333,1e+30,4.5,0.002,1e-27],"string":"€$\\u000f\\nA\'B\\"\\\\\\\\\\"/"}',
			},
		],
		[
			'{"b":1,"a":[true,null,"x"],"c":-0}',
			{ status: "ok", canonical: '{"a":[true,null,"x"],"b":1,"c":0}' },
		],
		[
			'{"\\ud83d\\ude00":1,"\\ue000":2}',
			{ status: "ok", canonical: '{"\u{1F600}":1,"\ue000":2}' },
		],
		[
			Buffer.from([0x22, 0xff, 0x22]),
			{ status: "error", phase: "input", code: "invalid_utf8" },
		],
		[
			Buffer.from([0xef, 0xbb, 0xbf, 0x31]),
			{ status: "error", phase: "syntax", code: "invalid_json" },
		],
		["{", { status: "error", phase: "syntax", code: "invalid_json" }],
		[
			'"\\ud800"',
			{ status: "error", phase: "resolution", code: "lone_surrogate" },
		],
		[
			'"\\uffff"',
			{ status: "error", phase: "resolution", code: "noncharacter" },
		],
		[
			"1e400",
			{ status: "error", phase: "resolution", code: "non_finite_number" },
		],
	];
	test(`cases under ${env}: output and refusal classes`, {
		skip: !available(env) && `${env} not installed`,
	}, () => {
		for (const [input, want] of cases) {
			const r = drive(
				["--subject", "baseline-jcs", "--env", env],
				request(input),
			);
			assert.equal(r.code, 0, r.stderr);
			const resp = JSON.parse(r.stdout);
			assert.equal(resp.case_id, "case-1");
			assert.equal(resp.status, want.status, `${input}: ${r.stdout}`);
			if (want.status === "ok") {
				assert.equal(resp.canonical_value, want.canonical);
				assert.equal(resp.output_sha256, sha256(want.canonical));
				assert.equal(resp.output_bytes, Buffer.byteLength(want.canonical));
			} else {
				assert.equal(resp.error_phase, want.phase, `${input}`);
				assert.equal(resp.error_code, want.code, `${input}`);
			}
		}
	});
}

test("planned and unknown environments are refused at handshake", () => {
	for (const env of [
		"browser-strict-csp",
		"browser-csp-wasm",
		"edge-isolate",
	]) {
		const r = drive([
			"--subject",
			"baseline-jcs",
			"--env",
			env,
			"--docpresser-handshake",
		]);
		assert.equal(r.code, 2);
		assert.equal(r.stdout, "");
		assert.match(r.stderr, /not implemented in this build/);
	}
	const r = drive([
		"--subject",
		"baseline-jcs",
		"--env",
		"chrome",
		"--docpresser-handshake",
	]);
	assert.equal(r.code, 2);
	assert.match(r.stderr, /unknown environment/);
});

test("a relative subject path is refused", () => {
	const r = drive([
		"--subject",
		"./subjects/baseline-jcs",
		"--env",
		"node",
		"--docpresser-handshake",
	]);
	assert.equal(r.code, 2);
	assert.match(r.stderr, /absolute path/);
});

test("unsupported operations and formats are answered without running the host", () => {
	const op = JSON.parse(
		drive(
			["--subject", "baseline-jcs", "--env", "node"],
			request("1", { operation: "extract_text" }),
		).stdout,
	);
	assert.equal(op.status, "unsupported");
	assert.equal(op.error_code, "unsupported_operation");
	const fmt = JSON.parse(
		drive(
			["--subject", "baseline-jcs", "--env", "node"],
			request("1", { format: "yaml" }),
		).stdout,
	);
	assert.equal(fmt.status, "unsupported");
	assert.equal(fmt.error_code, "unsupported_format");
});

test("a subject that fails to load is recorded, not run", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}throw new TypeError("refused at import");\n`,
	);
	const hs = drive([
		"--subject",
		dir,
		"--env",
		"node",
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 0, hs.stderr);
	const f = facts(hs.stderr);
	assert.equal(f.load.outcome, "failed");
	assert.equal(f.load.error_class, "TypeError");
	const r = drive(["--subject", dir, "--env", "node"], request("1"));
	assert.equal(r.code, 0, r.stderr);
	const resp = JSON.parse(r.stdout);
	assert.equal(resp.status, "unsupported");
	assert.equal(resp.error_code, "subject_load_failed");
});

test("a subject reporting another identity than it declares fails the handshake", (t) => {
	const dir = tempSubject(
		t,
		`export function describe() { return { id: "test-subject", version: "9.9.9" }; }\nexport function projectJcs() { return { ok: false, code: "nope" }; }\n`,
	);
	const r = drive([
		"--subject",
		dir,
		"--env",
		"node",
		"--docpresser-handshake",
	]);
	assert.equal(r.code, 2);
	assert.equal(r.stdout, "");
	const refused = message(r.stderr, "handshake refused");
	assert.equal(
		refused.text,
		"handshake refused: subject identity differs from subject.json",
	);
	assert.equal(refused.detail.declared_id, "test-subject");
	assert.equal(refused.detail.reported_version, "9.9.9");
});

test("the bridge deadline kills a hung host group, then exits 124", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() { for (;;) {} }\n`,
	);
	const started = Date.now();
	const r = drive(
		["--subject", dir, "--env", "node"],
		request("1", { budgets: { max_wall_ms: 400 } }),
	);
	const elapsed = Date.now() - started;
	assert.ok(elapsed < 6000, `took ${elapsed} ms`);
	assert.ok(elapsed >= 2000, "the driver did not wait past the case wall time");
	assert.equal(r.code, 124, r.stderr);
	assert.equal(r.stdout, "");
	const pgid = message(r.stderr, "host deadline exceeded").detail.host_group;
	t.after(() => killGroups([{ pid: pgid, pgid }]));
	assert.throws(() => process.kill(-pgid, 0), { code: "ESRCH" });
});

test("subject failures that are not answers exit non-zero with no stdout", (t) => {
	const throwing = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() { throw new RangeError("stack"); }\n`,
	);
	let r = drive(["--subject", throwing, "--env", "node"], request("1"));
	assert.equal(r.code, 3);
	assert.equal(r.stdout, "");
	const threw = message(r.stderr, "subject threw during the operation");
	assert.equal(threw.detail.error_class, "RangeError");
	assert.equal(threw.detail.operation, "project_jcs");

	const unmapped = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() { return { ok: false, code: "surprise" }; }\n`,
	);
	r = drive(["--subject", unmapped, "--env", "node"], request("1"));
	assert.equal(r.code, 3);
	assert.equal(r.stdout, "");
	assert.equal(
		message(r.stderr, "subject code has no mapping").detail.code,
		"surprise",
	);

	const malformed = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() { return { ok: true, bytes: "text" }; }\n`,
	);
	r = drive(["--subject", malformed, "--env", "node"], request("1"));
	assert.equal(r.code, 3);
	assert.match(r.stderr, /malformed result/);
});

test("console output from a subject cannot replace the result", (t) => {
	const dir = tempSubject(
		t,
		`${DESCRIBE}export function projectJcs() {
	console.log('JSHOST:deadbeef:{"phase":"run","ok":false,"code":"nope"}');
	console.log("noise");
	return { ok: true, bytes: new TextEncoder().encode("[]") };
}\n`,
	);
	const r = drive(["--subject", dir, "--env", "node"], request("[]"));
	assert.equal(r.code, 0, r.stderr);
	const resp = JSON.parse(r.stdout);
	assert.equal(resp.status, "ok");
	assert.equal(resp.canonical_value, "[]");
});

test("controls are not vacuous: each wrong result fails", async () => {
	const host = resolveHost("node");
	const baseline = await runControls(host);
	assert.equal(baseline.pass, true);

	const emit =
		'const emit = (o) => console.log("JSHOST:__NONCE__:" + JSON.stringify(o));\n';
	const variants = {
		"flipped expectation": {
			expectations: {
				"wasm-compile": { outcome: "threw", error_class: "CompileError" },
			},
		},
		"wrong evidence": {
			sources: {
				"wasm-compile": `${emit}emit({ outcome: "ran", evidence: false });\n`,
			},
		},
		"probe throws": {
			sources: {
				"wasm-compile": `${emit}emit({ outcome: "threw", error_class: "TypeError", message: "x" });\n`,
			},
		},
		"no result": { sources: { "wasm-compile": "// silent\n" } },
		"two results": {
			sources: {
				"wasm-compile": `${emit}emit({ outcome: "ran", evidence: true });\nemit({ outcome: "ran", evidence: true });\n`,
			},
		},
		"host exits non-zero": {
			sources: {
				"wasm-compile": `${emit}emit({ outcome: "ran", evidence: true });\nprocess.exit(1);\n`,
			},
		},
	};
	for (const [label, v] of Object.entries(variants)) {
		const expectations = {
			"wasm-compile": CONTROL_EXPECTATIONS.node["wasm-compile"],
			...(v.expectations || {}),
		};
		const sources = { ...CONTROL_SOURCES, ...(v.sources || {}) };
		const result = await runControls(host, expectations, sources);
		assert.equal(result.pass, false, label);
		assert.equal(result.results[0].pass, false, label);
	}

	// And through the handshake: a wrong control result refuses it.
	const hs = await handshake(loadSubject("baseline-jcs"), host, {
		expectations: {
			"eval-function": { outcome: "threw", error_class: "EvalError" },
		},
	});
	assert.equal(hs.ok, false);
	assert.equal(hs.reply, undefined);
	assert.match(hs.reason, /control/);
});
