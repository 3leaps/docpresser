#!/usr/bin/env node
// Standalone docpresser-driver/v0 subject driver that runs a pure ES-module
// subject under a selected JavaScript runtime environment.
//
//   node driver.mjs --subject <name|/abs/dir> --env <node|deno|bun>
//
// Handshake (--docpresser-handshake): runs the environment controls and a
// subject load probe, prints the handshake on stdout, and writes the recorded
// host facts and control results to stderr as one line prefixed
// "js-host-facts: ". A control with the wrong result fails the handshake.
//
// Case: reads one CaseRequest from stdin, runs it in a fresh host process, and
// prints one CaseResponse. Failures that are not a subject answer (a subject
// exception, an unmapped refusal code, a missing result) exit non-zero with no
// stdout, so they are recorded as a crash rather than as a refusal.
import fs from "node:fs";

import {
	BridgeError,
	handshake,
	loadSubject,
	resolveHost,
	runCase,
} from "./lib/bridge.mjs";

function parseArgs(argv) {
	const opts = { subject: null, env: null, handshake: false };
	for (let i = 0; i < argv.length; i++) {
		const arg = argv[i];
		if (arg === "--docpresser-handshake") {
			opts.handshake = true;
		} else if (arg === "--subject" || arg === "--env") {
			if (i + 1 >= argv.length) {
				throw new BridgeError(`${arg} needs a value`, 2);
			}
			opts[arg.slice(2)] = argv[++i];
		} else {
			throw new BridgeError(`unknown argument ${JSON.stringify(arg)}`, 2);
		}
	}
	if (!opts.subject || !opts.env) {
		throw new BridgeError(
			"usage: driver.mjs --subject <name|/abs/dir> --env <environment>",
			2,
		);
	}
	return opts;
}

async function main() {
	const opts = parseArgs(process.argv.slice(2));
	const host = resolveHost(opts.env);
	const subject = loadSubject(opts.subject);
	if (opts.handshake) {
		const result = await handshake(subject, host);
		process.stderr.write(`js-host-facts: ${JSON.stringify(result.facts)}\n`);
		if (!result.ok) {
			throw new BridgeError(`handshake refused: ${result.reason}`, 2);
		}
		process.stdout.write(`${JSON.stringify(result.reply)}\n`);
		return;
	}
	const request = JSON.parse(fs.readFileSync(0, "utf8"));
	const response = await runCase(subject, host, request);
	process.stdout.write(`${JSON.stringify(response)}\n`);
}

main().catch((err) => {
	const code = err instanceof BridgeError ? err.exitCode : 3;
	process.stderr.write(
		`js-host: ${err instanceof Error ? err.message : String(err)}\n`,
	);
	process.exit(code);
});
