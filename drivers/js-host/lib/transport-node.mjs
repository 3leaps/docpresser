// Result transport for hosts with node:fs (node and bun). Evaluated before the
// subject is imported: it binds the functions it needs at that moment, so a
// subject that later replaces console, process.stdout, fs exports or
// prototype methods cannot intercept or suppress the result line.
import * as fs from "node:fs";

// Copy the functions now: named imports of built-in modules are live
// bindings that module.syncBuiltinESMExports() can repoint.
const readFileSync = fs.readFileSync;
const writeSync = fs.writeSync;

const U8 = Uint8Array;
const charCodeAt = Function.prototype.call.bind(String.prototype.charCodeAt);

// readControl returns the bridge's control line from stdin (the per-case
// nonce). It reads stdin to the end, so nothing is left for the subject.
export function readControl() {
	const bytes = readFileSync(0);
	let text = "";
	for (let i = 0; i < bytes.length; i++) {
		if (bytes[i] === 10) {
			break;
		}
		text += String.fromCharCode(bytes[i]);
	}
	return text;
}

// writeAscii writes an ASCII string to stdout in full.
export function writeAscii(text) {
	const n = text.length;
	const buf = new U8(n);
	for (let i = 0; i < n; i++) {
		buf[i] = charCodeAt(text, i);
	}
	let off = 0;
	while (off < n) {
		try {
			off += writeSync(1, buf, off, n - off);
		} catch (err) {
			if (!err || err.code !== "EAGAIN") {
				throw err;
			}
		}
	}
}
