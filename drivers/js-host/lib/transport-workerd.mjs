// Result transport for the edge isolate. The worker's main module sets the
// run's nonce (sent in the request) before the shim and the subject load,
// and answers with the collected output once the shim has run.
let nonce = "";
let output = "";

export function setNonce(value) {
	nonce = String(value);
}

export function readControl() {
	return nonce;
}

export function writeAscii(text) {
	output += text;
}

export function takeOutput() {
	return output;
}
