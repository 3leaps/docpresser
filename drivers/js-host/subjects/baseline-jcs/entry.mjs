// baseline-jcs: a small RFC 8785 (JCS) reference built on JSON.parse.
//
// It exists to show that an environment runs plain ES modules; it is not a
// conformance target. What it checks, and what it does not:
//
//   - invalid_utf8: the input must decode as UTF-8 (fatal TextDecoder; a
//     byte-order mark is kept, so JSON.parse then refuses it as invalid_json);
//   - invalid_json: JSON.parse must accept the text;
//   - lone_surrogate, noncharacter: every decoded member name and string
//     value is scanned (I-JSON, RFC 7493 section 2.1);
//   - non_finite_number: a number that JSON.parse turns into an infinity.
//
// Not checked: duplicate member names (JSON.parse keeps the last one),
// integers outside binary64 precision (JSON.parse rounds them), and any size
// or depth limit. When an input has several defects, the code reported can
// differ from a scheme with a defined detection order. Very deep nesting can
// exhaust the host's stack; that is reported as a subject failure.
const ID = "baseline-jcs";
const VERSION = "0.1.0";

export function describe() {
	return { id: ID, version: VERSION };
}

function isNoncharacter(cp) {
	return (cp >= 0xfdd0 && cp <= 0xfdef) || (cp & 0xfffe) === 0xfffe;
}

function stringDefect(s) {
	for (let i = 0; i < s.length; i++) {
		const c = s.charCodeAt(i);
		let cp = c;
		if (c >= 0xd800 && c <= 0xdbff) {
			const d = i + 1 < s.length ? s.charCodeAt(i + 1) : -1;
			if (d < 0xdc00 || d > 0xdfff) {
				return "lone_surrogate";
			}
			cp = ((c - 0xd800) << 10) + (d - 0xdc00) + 0x10000;
			i++;
		} else if (c >= 0xdc00 && c <= 0xdfff) {
			return "lone_surrogate";
		}
		if (isNoncharacter(cp)) {
			return "noncharacter";
		}
	}
	return null;
}

function valueDefect(v) {
	if (typeof v === "string") {
		return stringDefect(v);
	}
	if (typeof v === "number") {
		return Number.isFinite(v) ? null : "non_finite_number";
	}
	if (Array.isArray(v)) {
		for (const item of v) {
			const d = valueDefect(item);
			if (d) {
				return d;
			}
		}
		return null;
	}
	if (v !== null && typeof v === "object") {
		for (const key of Object.keys(v)) {
			const d = stringDefect(key) || valueDefect(v[key]);
			if (d) {
				return d;
			}
		}
	}
	return null;
}

// serialize writes RFC 8785 output: members sorted by UTF-16 code units (the
// default sort order), numbers and strings as ECMAScript JSON.stringify.
function serialize(v) {
	if (v === null) {
		return "null";
	}
	if (
		typeof v === "boolean" ||
		typeof v === "number" ||
		typeof v === "string"
	) {
		return JSON.stringify(v);
	}
	if (Array.isArray(v)) {
		return `[${v.map(serialize).join(",")}]`;
	}
	const keys = Object.keys(v).sort();
	return `{${keys.map((k) => `${JSON.stringify(k)}:${serialize(v[k])}`).join(",")}}`;
}

export function projectJcs(bytes) {
	let text;
	try {
		text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(
			bytes,
		);
	} catch {
		return { ok: false, code: "invalid_utf8" };
	}
	let value;
	try {
		value = JSON.parse(text);
	} catch {
		return { ok: false, code: "invalid_json" };
	}
	const defect = valueDefect(value);
	if (defect) {
		return { ok: false, code: defect };
	}
	return { ok: true, bytes: new TextEncoder().encode(serialize(value)) };
}
