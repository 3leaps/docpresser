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
// Every control must also terminate normally (exit 0, no signal) with exactly
// one well-formed result line; anything else is a failure.

const EMIT = `const emit = (o) => console.log("JSHOST:__NONCE__:" + JSON.stringify(o));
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
	"eval-function": `${EMIT}
try {
	const a = (0, eval)("1 + 1");
	const b = new Function("return 3")();
	emit({ outcome: "ran", evidence: a + b });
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
	"eval-function": { outcome: "ran", evidence: 5 },
	"node-fs-import": { outcome: "ran", evidence: "function" },
};

// Expected control results per environment. Restricted environments (the
// browser pages and the edge isolate) add their refusal expectations when
// their hosts are implemented.
export const CONTROL_EXPECTATIONS = {
	node: RAN,
	deno: RAN,
	bun: RAN,
};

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
