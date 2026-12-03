// Host shim: copied into each case directory and run by the host runtime.
//
// It imports the subject entry declared in subject.json (through case.mjs), runs one operation on the
// input, and writes exactly one result line:
//
//   JSHOST:<nonce>:<json>
//
// The subject runs in the same realm, so everything the shim needs after the
// subject loads is fixed before the import:
//
// - the per-case nonce arrives on stdin and is consumed here, so the subject
//   cannot read it;
// - the result is written through transport.mjs, which bound its writer
//   before the subject loaded (console and stdout replacements do not reach
//   it);
// - the line is built by the serializer below from primitives, captured
//   functions and literal arrays only, never JSON.stringify, toJSON, btoa or
//   prototype methods a subject could replace;
// - output bytes are checked and copied with captured typed-array
//   intrinsics.
import { loadEntry, mode, operation, profile } from "./case.mjs";
import { inputBase64 } from "./input.mjs";
import { readControl, writeAscii } from "./transport.mjs";

const U8 = Uint8Array;
const uncurry = (fn) => Function.prototype.call.bind(fn);
const charCodeAt = uncurry(String.prototype.charCodeAt);
const TypedArrayPrototype = Object.getPrototypeOf(U8.prototype);
const typedArrayTag = uncurry(
	Object.getOwnPropertyDescriptor(TypedArrayPrototype, Symbol.toStringTag).get,
);
const typedArrayLength = uncurry(
	Object.getOwnPropertyDescriptor(TypedArrayPrototype, "length").get,
);
const HEX = "0123456789abcdef";
const B64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

const nonce = readControl();

function escapeString(s, limit) {
	let out = '"';
	const n = s.length < limit ? s.length : limit;
	for (let i = 0; i < n; i++) {
		const c = charCodeAt(s, i);
		if (c === 0x22) {
			out += '\\"';
		} else if (c === 0x5c) {
			out += "\\\\";
		} else if (c < 0x20 || c > 0x7e) {
			out += `\\u${HEX[(c >> 12) & 15]}${HEX[(c >> 8) & 15]}${HEX[(c >> 4) & 15]}${HEX[c & 15]}`;
		} else {
			out += s[i];
		}
	}
	return `${out}"`;
}

// serialize writes a record built by this shim: a literal array of
// [key, value] pairs, where a value is a string, a boolean, null, or another
// such record.
function serialize(pairs) {
	let out = "{";
	for (let i = 0; i < pairs.length; i++) {
		const key = pairs[i][0];
		const value = pairs[i][1];
		if (i > 0) {
			out += ",";
		}
		out += `${escapeString(key, 64)}:`;
		if (typeof value === "string") {
			out += escapeString(value, 1 << 30);
		} else if (typeof value === "boolean") {
			out += value ? "true" : "false";
		} else if (value === null) {
			out += "null";
		} else {
			out += serialize(value);
		}
	}
	return `${out}}`;
}

function emit(pairs) {
	writeAscii(`JSHOST:${nonce}:${serialize(pairs)}\n`);
}

function base64Encode(bytes, n) {
	let out = "";
	let i = 0;
	for (; i + 2 < n; i += 3) {
		const v = (bytes[i] << 16) | (bytes[i + 1] << 8) | bytes[i + 2];
		out +=
			B64[(v >> 18) & 63] +
			B64[(v >> 12) & 63] +
			B64[(v >> 6) & 63] +
			B64[v & 63];
	}
	if (n - i === 1) {
		const v = bytes[i] << 16;
		out += `${B64[(v >> 18) & 63]}${B64[(v >> 12) & 63]}==`;
	} else if (n - i === 2) {
		const v = (bytes[i] << 16) | (bytes[i + 1] << 8);
		out += `${B64[(v >> 18) & 63]}${B64[(v >> 12) & 63]}${B64[(v >> 6) & 63]}=`;
	}
	return out;
}

function base64Decode(text) {
	const bin = atob(text);
	const out = new U8(bin.length);
	for (let i = 0; i < bin.length; i++) {
		out[i] = charCodeAt(bin, i);
	}
	return out;
}

// copyUint8Array returns a private copy of a genuine Uint8Array, or null.
function copyUint8Array(value) {
	if (typedArrayTag(value) !== "Uint8Array") {
		return null;
	}
	const n = typedArrayLength(value);
	const copy = new U8(n);
	for (let i = 0; i < n; i++) {
		copy[i] = value[i];
	}
	return copy;
}

function readString(obj, key) {
	try {
		const v = obj[key];
		return typeof v === "string" ? v : null;
	} catch {
		return null;
	}
}

function errorFacts(err) {
	const isObject = err !== null && typeof err === "object";
	const name = isObject ? readString(err, "name") : null;
	const message = isObject ? readString(err, "message") : null;
	return [
		["error_class", name === null ? `non-Error ${typeof err}` : name],
		[
			"message",
			message === null
				? ""
				: message.length > 500
					? escapeCut(message)
					: message,
		],
	];
}

function escapeCut(s) {
	let out = "";
	for (let i = 0; i < 500; i++) {
		out += s[i];
	}
	return out;
}

const input = base64Decode(inputBase64);
// The operations a subject may export, by protocol name.
const functionName =
	operation === "project_jcs"
		? "projectJcs"
		: operation === "project_ijson"
			? "projectIjson"
			: operation === "load_value"
				? "loadValue"
				: null;

let subject = null;
try {
	subject = await loadEntry();
} catch (err) {
	const facts = errorFacts(err);
	emit([["phase", "load"], ["ok", false], facts[0], facts[1]]);
}

if (subject !== null) {
	if (mode === "describe") {
		try {
			const d = subject.describe();
			const id =
				d !== null && typeof d === "object" ? readString(d, "id") : null;
			const version =
				d !== null && typeof d === "object" ? readString(d, "version") : null;
			emit([
				["phase", "describe"],
				["ok", true],
				[
					"describe",
					[
						["id", id === null ? "" : id],
						["version", version === null ? "" : version],
					],
				],
			]);
		} catch (err) {
			const facts = errorFacts(err);
			emit([["phase", "describe"], ["ok", false], facts[0], facts[1]]);
		}
	} else {
		const fn = functionName === null ? undefined : subject[functionName];
		if (typeof fn !== "function") {
			emit([
				["phase", "run"],
				["ok", false],
				["missing_operation", operation],
			]);
		} else {
			let result;
			let threw = null;
			try {
				// The request profile ("" for none); subject.json lists the
				// profiles the subject accepts.
				result = await fn(input, { profile });
			} catch (err) {
				threw = err;
			}
			if (threw !== null) {
				const facts = errorFacts(threw);
				emit([["phase", "run"], ["threw", true], facts[0], facts[1]]);
			} else {
				const isObject = result !== null && typeof result === "object";
				let ok;
				try {
					ok = isObject ? result.ok : undefined;
				} catch {
					ok = undefined;
				}
				let bytes = null;
				if (ok === true) {
					try {
						bytes = copyUint8Array(result.bytes);
					} catch {
						bytes = null;
					}
				}
				const code = ok === false ? readString(result, "code") : null;
				const limit = ok === false ? readString(result, "limit") : null;
				// An optional document count: a non-negative safe integer.
				let documents = null;
				if (bytes !== null) {
					try {
						const n = result.documents;
						if (
							typeof n === "number" &&
							n >= 0 &&
							n <= 0x1fffffffffffff &&
							n % 1 === 0
						) {
							documents = `${n}`;
						}
					} catch {
						documents = null;
					}
				}
				if (bytes !== null && documents !== null) {
					emit([
						["phase", "run"],
						["ok", true],
						["output_base64", base64Encode(bytes, typedArrayLength(bytes))],
						["documents", documents],
					]);
				} else if (bytes !== null) {
					emit([
						["phase", "run"],
						["ok", true],
						["output_base64", base64Encode(bytes, typedArrayLength(bytes))],
					]);
				} else if (code !== null) {
					// Two literals: assigning an index could reach an inherited
					// setter.
					if (limit === null) {
						emit([
							["phase", "run"],
							["ok", false],
							["code", code],
						]);
					} else {
						emit([
							["phase", "run"],
							["ok", false],
							["code", code],
							["limit", limit],
						]);
					}
				} else {
					emit([
						["phase", "run"],
						["ok", false],
						["bad_result", true],
					]);
				}
			}
		}
	}
}
