// The driver's only stderr writer.
//
// The coordinator reads certain phrases on a driver's stderr as an
// out-of-memory kill. So every stderr line is built here:
//
// - messages are driver-authored constants;
// - every other value (subject or manifest text, paths, parse messages, host
//   and supervisor output) is written as lowercase hexadecimal of its UTF-8
//   bytes, in a field whose name ends in "_hex"; numbers, booleans and null
//   are written as they are;
// - as a final guard, a line that still contains a phrase is replaced by a
//   fixed line carrying the original as line_hex.
//
// The hexadecimal alphabet (0-9a-f) cannot spell any phrase.

// The phrases internal/containment matches, lower-cased, case-insensitively.
// A Go test checks that this list matches containment's exactly.
export const CLASSIFIER_PHRASES = [
	"out of memory",
	"memoryerror",
	"cannot allocate memory",
];

export function hex(text) {
	return Buffer.from(String(text ?? ""), "utf8").toString("hex");
}

function plain(value) {
	return (
		value === null ||
		typeof value === "boolean" ||
		(typeof value === "number" && Number.isFinite(value))
	);
}

// encodeFields encodes a flat record: plain values stay, anything else is
// written as <key>_hex (objects and arrays as hex of their JSON).
export function encodeFields(fields) {
	const out = {};
	for (const [key, value] of Object.entries(fields || {})) {
		if (value === undefined) {
			continue;
		}
		if (plain(value)) {
			out[key] = value;
		} else if (typeof value === "string") {
			out[`${key}_hex`] = hex(value);
		} else {
			out[`${key}_hex`] = hex(JSON.stringify(value));
		}
	}
	return out;
}

// encodeDeep encodes a nested record: every string leaf becomes <key>_hex
// (array elements are encoded in place), except under the keys in literal,
// whose values the driver itself authors from a fixed vocabulary.
export function encodeDeep(value, literal, key = "") {
	if (plain(value)) {
		return value;
	}
	if (typeof value === "string") {
		return literal.has(key) ? value : hex(value);
	}
	if (Array.isArray(value)) {
		return value.map((item) => encodeDeep(item, literal, key));
	}
	const out = {};
	for (const [k, v] of Object.entries(value)) {
		if (v === undefined) {
			continue;
		}
		const keep = plain(v) || (typeof v === "string" && literal.has(k));
		const holdsStrings =
			Array.isArray(v) && v.some((item) => typeof item === "string");
		const name =
			keep || (typeof v === "object" && !holdsStrings) ? k : `${k}_hex`;
		out[name] = encodeDeep(v, literal, k);
	}
	return out;
}

// guard returns the line unchanged, or a fixed replacement when it contains a
// classifier phrase.
export function guard(line) {
	const lower = line.toLowerCase();
	if (CLASSIFIER_PHRASES.some((phrase) => lower.includes(phrase))) {
		return `js-host: stderr line withheld ${JSON.stringify({ line_hex: hex(line) })}\n`;
	}
	return line;
}

// messageLine builds "<prefix><constant message> {encoded detail}".
export function messageLine(prefix, message, detail) {
	const encoded = encodeFields(detail);
	const tail =
		Object.keys(encoded).length > 0 ? ` ${JSON.stringify(encoded)}` : "";
	return guard(`${prefix}${message}${tail}\n`);
}

// recordLine builds "<prefix><encoded JSON record>".
export function recordLine(prefix, record, literal = new Set()) {
	return guard(`${prefix}${JSON.stringify(encodeDeep(record, literal))}\n`);
}

export function writeMessage(prefix, message, detail) {
	process.stderr.write(messageLine(prefix, message, detail));
}

export function writeRecord(prefix, record, literal) {
	process.stderr.write(recordLine(prefix, record, literal));
}
