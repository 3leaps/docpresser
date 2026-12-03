// Host supervisor: trusted code that runs one host process in its own process
// group and makes sure nothing from that group outlives the case.
//
// The bridge starts it detached, so it leads a new process group, and writes
// one JSON line on stdin: { binary, args, cwd, env, hostStdin, relay }. It
// keeps that stdin open for as long as the bridge lives.
//
// With relay set (browser hosts), the host gets no stdin; its fds 3 and 4 are
// the browser's --remote-debugging-pipe, relayed to and from the bridge on
// the supervisor's fds 4 and 5.
//
// - The host runs in the supervisor's group, with stdout and stderr inherited
//   (the bridge's pipes) and hostStdin written to its stdin.
// - When the host exits, the supervisor writes { exit_code, signal } to fd 3
//   and then kills its whole process group, including any descendant that
//   still holds the output pipes.
// - When the bridge goes away first (exited or killed), it kills the group at
//   once. It watches for that two independent ways: its stdin from the
//   bridge ending, closing or failing, and a poll of the bridge's pid
//   (passed as --bridge-pid) and of its own parent pid.
import { spawn } from "node:child_process";
import fs from "node:fs";
import net from "node:net";

const flag = process.argv.indexOf("--bridge-pid");
const bridgePid = flag >= 0 ? Number(process.argv[flag + 1]) : 0;
const initialParent = process.ppid;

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
			stdio: config.relay
				? ["ignore", "inherit", "inherit", "pipe", "pipe"]
				: ["pipe", "inherit", "inherit"],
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
	if (config.relay) {
		const toHost = new net.Socket({ fd: 4, readable: true, writable: false });
		const fromHost = new net.Socket({ fd: 5, readable: false, writable: true });
		for (const stream of [toHost, fromHost, child.stdio[3], child.stdio[4]]) {
			stream.on("error", () => {});
		}
		toHost.pipe(child.stdio[3]);
		child.stdio[4].pipe(fromHost);
	} else {
		child.stdin.on("error", () => {});
		child.stdin.end(config.hostStdin);
	}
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
function alive(pid) {
	try {
		process.kill(pid, 0);
		return true;
	} catch (err) {
		return err.code === "EPERM";
	}
}

if (!(bridgePid > 0)) {
	killGroup();
}
setInterval(() => {
	if (process.ppid !== initialParent || !alive(bridgePid)) {
		killGroup();
	}
}, 100);

process.stdin.on("end", killGroup);
process.stdin.on("close", killGroup);
process.stdin.on("error", killGroup);
