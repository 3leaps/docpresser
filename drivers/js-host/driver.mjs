#!/usr/bin/env node
// Standalone docpresser-driver/v0 subject driver that runs a pure ES-module
// subject under a selected JavaScript runtime environment.
//
//   node driver.mjs --subject <name|/abs/dir> --env <environment>
//                   [--browser </abs/path/to/chrome-headless-shell>]
//                   [--workerd </abs/path/to/workerd>]
//                   [--packages </abs/dir/of/package/archives>]
//
// Environments: node, deno, bun, browser-strict-csp, browser-csp-wasm,
// edge-isolate. The browser environments need --browser and edge-isolate needs
// --workerd; neither binary is ever taken from PATH.
//
// Handshake (--docpresser-handshake): runs the environment controls and a
// subject load probe, prints the handshake on stdout, and writes the recorded
// host facts and control results to stderr as one line prefixed
// "js-host-facts: ". A control with the wrong result fails the handshake.
//
// Case: reads one CaseRequest from stdin, runs it in a fresh host process, and
// prints one CaseResponse. Failures that are not a subject answer (a subject
// exception, an unmapped refusal code, a missing result) exit non-zero with no
// stdout, so they are recorded as a crash rather than as a refusal. When a host
// terminates abnormally, the driver writes the host's status to stderr as a
// line prefixed "js-host-host-failure: ". A host killed by a signal in
// MIRRORED_SIGNALS is mirrored: the driver re-raises that signal on itself.
// The case deadline is the one other exception: the driver kills the host
// group, waits past the case's wall time, and exits 124. Any other abnormal
// termination, including every non-zero host exit code, ends the driver with
// exit 3; the host's code is only in the failure line.
//
// Every stderr line goes through lib/stderr.mjs, which writes messages as
// driver-authored constants and every other value hex-encoded, so subject,
// manifest or host text cannot put a phrase the coordinator classifies on
// stderr. Node's own uncaught-error and warning output is routed there too.
import fs from "node:fs";

import {
	BridgeError,
	handshake,
	loadSubject,
	resolveHost,
	runCase,
} from "./lib/bridge.mjs";
import { writeMessage, writeRecord } from "./lib/stderr.mjs";

// Keys in the facts record whose values the driver authors from a fixed
// vocabulary; every other string in it is hex-encoded.
const FACTS_LITERAL_KEYS = new Set(["environment", "provenance", "outcome"]);

// Node prints uncaught errors and warnings to stderr itself; route them
// through the writer instead.
process.removeAllListeners("warning");
process.on("warning", (warning) => {
	writeMessage("js-host: ", "runtime warning", {
		name: warning?.name,
		message: warning?.message,
	});
});
for (const event of ["uncaughtException", "unhandledRejection"]) {
	process.on(event, (err) => {
		writeMessage("js-host: ", "unexpected driver error", {
			error: err instanceof Error ? `${err.name}: ${err.message}` : String(err),
		});
		process.exit(3);
	});
}

function parseArgs(argv) {
	const opts = {
		subject: null,
		env: null,
		browser: null,
		workerd: null,
		packages: null,
		handshake: false,
	};
	for (let i = 0; i < argv.length; i++) {
		const arg = argv[i];
		if (arg === "--docpresser-handshake") {
			opts.handshake = true;
		} else if (
			arg === "--subject" ||
			arg === "--env" ||
			arg === "--browser" ||
			arg === "--workerd" ||
			arg === "--packages"
		) {
			if (i + 1 >= argv.length) {
				throw new BridgeError(`${arg} needs a value`, 2);
			}
			opts[arg.slice(2)] = argv[++i];
		} else {
			throw new BridgeError("unknown argument", 2, {
				detail: { argument: arg },
			});
		}
	}
	if (!opts.subject || !opts.env) {
		throw new BridgeError(
			"usage: driver.mjs --subject <name|/abs/dir> --env <environment> [--browser <path>] [--workerd <path>] [--packages <dir>]",
			2,
		);
	}
	return opts;
}

async function main() {
	// Host supervision relies on POSIX process groups.
	if (process.platform === "win32") {
		throw new BridgeError("js-host does not run on Windows", 2);
	}
	const opts = parseArgs(process.argv.slice(2));
	const host = resolveHost(opts.env, {
		browser: opts.browser,
		workerd: opts.workerd,
	});
	const subject = loadSubject(opts.subject, { packages: opts.packages });
	if (opts.handshake) {
		const result = await handshake(subject, host);
		writeRecord("js-host-facts: ", result.facts, FACTS_LITERAL_KEYS);
		if (!result.ok) {
			throw new BridgeError(`handshake refused: ${result.reason}`, 2, {
				detail: result.detail,
			});
		}
		process.stdout.write(`${JSON.stringify(result.reply)}\n`);
		return;
	}
	const request = JSON.parse(fs.readFileSync(0, "utf8"));
	const response = await runCase(subject, host, request);
	process.stdout.write(`${JSON.stringify(response)}\n`);
}

// Fatal signals a host can die by that the driver can re-raise on itself.
// Others (for example SIGPIPE, which Node ignores) end the driver with exit 3.
const MIRRORED_SIGNALS = new Set([
	"SIGKILL",
	"SIGTERM",
	"SIGINT",
	"SIGHUP",
	"SIGQUIT",
	"SIGABRT",
	"SIGSEGV",
	"SIGBUS",
	"SIGILL",
	"SIGFPE",
	"SIGTRAP",
	"SIGSYS",
	"SIGALRM",
	"SIGXCPU",
	"SIGXFSZ",
]);

function sleep(ms) {
	return new Promise((resolve) => setTimeout(resolve, ms));
}

main().catch(async (err) => {
	const bridgeError = err instanceof BridgeError ? err : null;
	if (bridgeError) {
		writeMessage("js-host: ", bridgeError.message, bridgeError.detail);
	} else {
		writeMessage("js-host: ", "unexpected driver error", {
			error: err instanceof Error ? `${err.name}: ${err.message}` : String(err),
		});
	}
	if (bridgeError?.failure) {
		writeRecord("js-host-host-failure: ", bridgeError.failure);
	}
	if (bridgeError?.holdMs) {
		await sleep(bridgeError.holdMs);
	}
	const sig = bridgeError?.hostSignal;
	if (sig && MIRRORED_SIGNALS.has(sig)) {
		// Mirror the host's death so the coordinator records the same signal.
		process.removeAllListeners(sig);
		process.kill(process.pid, sig);
		await sleep(200);
	}
	process.exit(bridgeError ? bridgeError.exitCode : 3);
});
