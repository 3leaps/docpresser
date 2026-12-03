// Result transport for the browser hosts. Evaluated before the subject is
// imported: it keeps the __jsHost binding the bridge added to the page (over
// the DevTools protocol, before navigation), so a subject that later replaces
// or deletes globalThis.__jsHost cannot redirect the result line. The bridge
// requires exactly one tagged result line per page.
import { nonce } from "./nonce.mjs";

const report = globalThis.__jsHost;
if (typeof report !== "function") {
	throw new Error("the result binding is missing");
}

export function readControl() {
	return nonce;
}

export function writeAscii(text) {
	report(text);
}
