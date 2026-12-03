// Result transport for Deno. Evaluated before the subject is imported: it
// binds Deno's stdin and stdout methods at that moment, so a subject that
// later replaces console, Deno.stdout or prototype methods cannot intercept or
// suppress the result line.
const U8 = Uint8Array;
const charCodeAt = Function.prototype.call.bind(String.prototype.charCodeAt);
const readSync = Deno.stdin.readSync.bind(Deno.stdin);
const writeSync = Deno.stdout.writeSync.bind(Deno.stdout);

// readControl returns the bridge's control line from stdin (the per-case
// nonce). It reads stdin to the end, so nothing is left for the subject.
export function readControl() {
	const chunk = new U8(4096);
	let text = "";
	let done = false;
	for (;;) {
		const n = readSync(chunk);
		if (n === null) {
			break;
		}
		for (let i = 0; i < n && !done; i++) {
			if (chunk[i] === 10) {
				done = true;
			} else {
				text += String.fromCharCode(chunk[i]);
			}
		}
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
	// Track sizes in plain numbers: typed-array length is a prototype getter
	// a subject could replace.
	let pending = buf;
	let remaining = n;
	while (remaining > 0) {
		const written = writeSync(pending);
		remaining -= written;
		const rest = new U8(remaining);
		for (let i = 0; i < remaining; i++) {
			rest[i] = pending[written + i];
		}
		pending = rest;
	}
}
