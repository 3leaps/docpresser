// Environment controls. Each control is a small self-contained module run by
// the host exactly as a subject case is. Its expected result is fixed per
// environment, and a control passes only when it gives that result for the
// expected reason:
//
//   - "ran": the control reports the exact evidence its operation computes
//     (a value only that operation produces);
//   - "threw": the control reports the expected error class (and message
//     pattern, when one is given). Used by restricted environments.
//
// In the browser environments the expected reason also includes the
// Content-Security-Policy violations the browser reported: a refusal counts
// only when exactly the expected violations were reported, and a control
// expected to run must cause none. A control page with an uncaught exception
// or a crash fails.
//
// Every control must also terminate normally (exit 0, no signal) with exactly
// one well-formed result line; anything else is a failure.

// Controls report through the page binding in a browser, and on stdout in
// the other hosts.
const EMIT = `const out = typeof globalThis.__jsHost === "function" ? globalThis.__jsHost : (line) => console.log(line);
const emit = (o) => out("JSHOST:__NONCE__:" + JSON.stringify(o));
const fail = (e) => emit({ outcome: "threw", error_class: e && typeof e.name === "string" ? e.name : typeof e, message: String(e && e.message !== undefined ? e.message : e).slice(0, 300) });`;

export const CONTROL_SOURCES = {
	"trivial-module": `${EMIT}
emit({ outcome: "ran", evidence: 6 * 7 });
`,
	"wasm-compile": `${EMIT}
try {
	const m = new WebAssembly.Module(new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0]));
	emit({ outcome: "ran", evidence: m instanceof WebAssembly.Module && WebAssembly.Module.exports(m).length === 0 });
} catch (e) {
	fail(e);
}
`,
	"indirect-eval": `${EMIT}
try {
	emit({ outcome: "ran", evidence: (0, eval)("1 + 1") });
} catch (e) {
	fail(e);
}
`,
	"function-constructor": `${EMIT}
try {
	emit({ outcome: "ran", evidence: new Function("return 3")() });
} catch (e) {
	fail(e);
}
`,
	"node-fs-import": `${EMIT}
try {
	const fs = await import("node:fs");
	emit({ outcome: "ran", evidence: typeof fs.readFileSync });
} catch (e) {
	fail(e);
}
`,
};

// The runtime probe reports the host's name and version from a process that
// runs nothing else (in particular, never subject code).
export const RUNTIME_PROBE_SOURCE = `const g = globalThis;
let facts = { name: "unknown", version: "" };
if (typeof g.Bun !== "undefined" && g.Bun && typeof g.Bun.version === "string") {
	facts = { name: "bun", version: g.Bun.version };
} else if (typeof g.Deno !== "undefined" && g.Deno && g.Deno.version && typeof g.Deno.version.deno === "string") {
	facts = { name: "deno", version: g.Deno.version.deno, v8: String(g.Deno.version.v8) };
} else if (typeof g.process !== "undefined" && g.process && g.process.versions && typeof g.process.versions.node === "string") {
	facts = { name: "node", version: g.process.versions.node, v8: String(g.process.versions.v8) };
}
console.log("JSHOST:__NONCE__:" + JSON.stringify(facts));
`;

const RAN = {
	"trivial-module": { outcome: "ran", evidence: 42 },
	"wasm-compile": { outcome: "ran", evidence: true },
	"indirect-eval": { outcome: "ran", evidence: 2 },
	"function-constructor": { outcome: "ran", evidence: 3 },
	"node-fs-import": { outcome: "ran", evidence: "function" },
};

// Browser refusals, as Chromium reports them: the thrown error class, and the
// policy violation the browser itself reports over the DevTools protocol
// (violated directive, violation type, blocked URL when there is one).
const EVAL_REFUSED = {
	outcome: "threw",
	error_class: "EvalError",
	violations: [
		{ directive: "script-src", type: "kEvalViolation", blocked: null },
	],
};
const WASM_REFUSED = {
	outcome: "threw",
	error_class: "CompileError",
	violations: [
		{ directive: "script-src", type: "kWasmEvalViolation", blocked: null },
	],
};
// import("node:fs") in a page: the node: URL is not 'self', so the module
// script request itself is refused, and the import rejects with a TypeError.
const NODE_FS_REFUSED = {
	outcome: "threw",
	error_class: "TypeError",
	message_pattern: "^Failed to fetch dynamically imported module",
	violations: [
		{ directive: "script-src-elem", type: "kURLViolation", blocked: "node" },
	],
};

// Edge-isolate refusals, as workerd reports them: there is no policy report,
// only the error the runtime throws, matched exactly.
const EDGE_EVAL_REFUSED = {
	outcome: "threw",
	error_class: "EvalError",
	message_pattern: "^Code generation from strings disallowed for this context$",
};
const EDGE_WASM_REFUSED = {
	outcome: "threw",
	error_class: "CompileError",
	message_pattern:
		"^WebAssembly\\.Module\\(\\): Wasm code generation disallowed by embedder$",
};

// Expected control results per environment. In the edge isolate, node:fs
// resolves: at the pinned compatibility date workerd provides it by default,
// backed by its own virtual file system (no host files).
export const CONTROL_EXPECTATIONS = {
	node: RAN,
	deno: RAN,
	bun: RAN,
	"browser-strict-csp": {
		"trivial-module": RAN["trivial-module"],
		"wasm-compile": WASM_REFUSED,
		"indirect-eval": EVAL_REFUSED,
		"function-constructor": EVAL_REFUSED,
		"node-fs-import": NODE_FS_REFUSED,
	},
	"browser-csp-wasm": {
		"trivial-module": RAN["trivial-module"],
		"wasm-compile": RAN["wasm-compile"],
		"indirect-eval": EVAL_REFUSED,
		"function-constructor": EVAL_REFUSED,
		"node-fs-import": NODE_FS_REFUSED,
	},
	"edge-isolate": {
		"trivial-module": RAN["trivial-module"],
		"wasm-compile": EDGE_WASM_REFUSED,
		"indirect-eval": EDGE_EVAL_REFUSED,
		"function-constructor": EDGE_EVAL_REFUSED,
		"node-fs-import": RAN["node-fs-import"],
	},
};

// violationsMatch requires the observed violations to be exactly the expected
// ones (directive, type and blocked URL; any order), each enforced.
function violationsMatch(expected, observed) {
	const key = (v) => JSON.stringify([v.directive, v.type, v.blocked ?? null]);
	if (observed.some((v) => v.disposition !== "enforce")) {
		return false;
	}
	const want = expected.map(key).sort();
	const got = observed.map(key).sort();
	return JSON.stringify(want) === JSON.stringify(got);
}

// evaluateControl compares one observed control result with its expectation.
// observed is runHost's result: the host's exit status (status), the tagged
// result lines (results) and the count of malformed tagged lines. Any
// abnormal termination or malformed line fails the control before its result
// is read.
export function evaluateControl(expected, observed) {
	if (observed.timedOut) {
		return {
			pass: false,
			reason: "control did not finish before its deadline",
		};
	}
	if (observed.overflow || observed.spawnError) {
		return {
			pass: false,
			reason: observed.overflow
				? "control output exceeded the cap"
				: `host failed to start: ${observed.spawnError}`,
		};
	}
	if (observed.incomplete) {
		return {
			pass: false,
			reason: "the host ended before the control finished",
		};
	}
	if (observed.protocolError) {
		return {
			pass: false,
			reason: `browser protocol failure: ${observed.protocolError}`,
		};
	}
	if (observed.httpStatus !== undefined && observed.httpStatus !== 200) {
		return {
			pass: false,
			reason: `the isolate answered with HTTP status ${observed.httpStatus}`,
		};
	}
	if (observed.extraTargets?.length > 0) {
		return {
			pass: false,
			reason: `unexpected targets in the control browser: ${observed.extraTargets.join(", ")}`,
		};
	}
	if (observed.crashed) {
		return { pass: false, reason: "the page crashed" };
	}
	if (observed.exceptions > 0) {
		return {
			pass: false,
			reason: `${observed.exceptions} uncaught exception(s) in the page`,
		};
	}
	// A settled browser page is judged on its own window, not on how the
	// browser ended afterwards; every other host must exit normally.
	if (!observed.settled) {
		if (!observed.status) {
			return { pass: false, reason: "no exit status for the control host" };
		}
		if (observed.status.signal) {
			return {
				pass: false,
				reason: `host killed by ${observed.status.signal}`,
			};
		}
		if (observed.status.exit_code !== 0) {
			return {
				pass: false,
				reason: `host exited ${observed.status.exit_code}`,
			};
		}
	}
	if (observed.malformed !== 0) {
		return {
			pass: false,
			reason: `${observed.malformed} malformed result line(s)`,
		};
	}
	if (observed.results.length !== 1) {
		return {
			pass: false,
			reason: `expected exactly one result line, got ${observed.results.length}`,
		};
	}
	const got = observed.results[0];
	const violations = observed.violations || [];
	if (!violationsMatch(expected.violations || [], violations)) {
		return {
			pass: false,
			reason: `policy violations ${JSON.stringify(violations)}, expected ${JSON.stringify(expected.violations || [])}`,
		};
	}
	if (got === null || typeof got !== "object") {
		return { pass: false, reason: "result is not an object" };
	}
	if (got.outcome !== expected.outcome) {
		return {
			pass: false,
			reason: `outcome ${JSON.stringify(got.outcome)}, expected ${JSON.stringify(expected.outcome)}`,
		};
	}
	if (expected.outcome === "ran") {
		if (JSON.stringify(got.evidence) !== JSON.stringify(expected.evidence)) {
			return {
				pass: false,
				reason: `evidence ${JSON.stringify(got.evidence)}, expected ${JSON.stringify(expected.evidence)}`,
			};
		}
		return {
			pass: true,
			reason: `ran with evidence ${JSON.stringify(got.evidence)}`,
		};
	}
	if (expected.outcome === "threw") {
		if (got.error_class !== expected.error_class) {
			return {
				pass: false,
				reason: `error class ${JSON.stringify(got.error_class)}, expected ${JSON.stringify(expected.error_class)}`,
			};
		}
		if (
			expected.message_pattern &&
			!new RegExp(expected.message_pattern).test(String(got.message))
		) {
			return {
				pass: false,
				reason: `message ${JSON.stringify(got.message)} does not match the expected reason`,
			};
		}
		return { pass: true, reason: `threw ${got.error_class}` };
	}
	return {
		pass: false,
		reason: `unknown expected outcome ${JSON.stringify(expected.outcome)}`,
	};
}
