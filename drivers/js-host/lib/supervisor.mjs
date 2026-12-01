// Host supervisor: trusted code that runs one host process in its own process
// group and makes sure nothing from that group outlives the case.
//
// The bridge starts it detached, so it leads a new process group, and writes
// one JSON line on stdin: { binary, args, cwd, env, hostStdin }. It keeps that
// stdin open for as long as the bridge lives.
//
// - The host runs in the supervisor's group, with stdout and stderr inherited
//   (the bridge's pipes) and hostStdin written to its stdin.
// - When the host exits, the supervisor writes { exit_code, signal } to fd 3
//   and then kills its whole process group, including any descendant that
//   still holds the output pipes.
// - When its stdin closes before that (the bridge exited or was killed), it
//   kills the group at once.
import { spawn } from "node:child_process";
import fs from "node:fs";

function killGroup() {
	try {
		process.kill(0, "SIGKILL");
	} catch {
		process.exit(70);
	}
}

function report(status) {
	try {
		fs.writeSync(3, `${JSON.stringify(status)}\n`);
	} catch {
		// the bridge is gone; nothing to report to
	}
}

let buffered = "";
let started = false;

function start(config) {
	started = true;
	let child;
	try {
		child = spawn(config.binary, config.args, {
			cwd: config.cwd,
			env: config.env,
			stdio: ["pipe", "inherit", "inherit"],
		});
	} catch (err) {
		report({ spawn_error: String(err && err.message) });
		killGroup();
		return;
	}
	child.on("error", (err) => {
		report({ spawn_error: String(err && err.message) });
		killGroup();
	});
	child.stdin.on("error", () => {});
	child.stdin.end(config.hostStdin);
	child.on("exit", (code, signal) => {
		report({ exit_code: code, signal });
		killGroup();
	});
}

process.stdin.on("data", (chunk) => {
	if (started) {
		return;
	}
	buffered += chunk.toString("utf8");
	const newline = buffered.indexOf("\n");
	if (newline >= 0) {
		start(JSON.parse(buffered.slice(0, newline)));
	}
});
process.stdin.on("end", killGroup);
process.stdin.on("error", killGroup);
