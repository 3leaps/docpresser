// Readers for the driver's stderr lines (see lib/stderr.mjs). They decode
// "<key>_hex" fields back to "<key>" so tests can assert on the values.
import assert from "node:assert/strict";

function unhex(value) {
	if (typeof value === "string") {
		return Buffer.from(value, "hex").toString("utf8");
	}
	if (Array.isArray(value)) {
		return value.map(unhex);
	}
	return value;
}

export function decode(value) {
	if (Array.isArray(value)) {
		return value.map(decode);
	}
	if (value === null || typeof value !== "object") {
		return value;
	}
	const out = {};
	for (const [key, v] of Object.entries(value)) {
		if (key.endsWith("_hex")) {
			out[key.slice(0, -4)] = Array.isArray(v) ? v.map(decodeLeaf) : unhex(v);
		} else {
			out[key] = decode(v);
		}
	}
	return out;
}

// Array elements under a _hex key are hex strings or nested records.
function decodeLeaf(item) {
	return typeof item === "string" ? unhex(item) : decode(item);
}

// record returns the decoded JSON record on the stderr line with prefix.
export function record(stderr, prefix) {
	const line = stderr.split("\n").find((l) => l.startsWith(prefix));
	assert.ok(line, `no ${prefix} line in: ${stderr}`);
	return decode(JSON.parse(line.slice(prefix.length)));
}

// message returns { text, detail } for the first "js-host: <text>" line that
// starts with text.
export function message(stderr, text) {
	const line = stderr.split("\n").find((l) => l.startsWith(`js-host: ${text}`));
	assert.ok(line, `no "js-host: ${text}" line in: ${stderr}`);
	// The detail record has no spaces, so it starts at the last " {".
	const brace = line.lastIndexOf(" {");
	if (brace >= 0) {
		try {
			return {
				text: line.slice(9, brace),
				detail: decode(JSON.parse(line.slice(brace + 1))),
			};
		} catch {
			// a brace inside the constant message
		}
	}
	return { text: line.slice(9), detail: {} };
}
