// Process bookkeeping for the js-host tests. Every lookup is scoped to this
// checkout's exact supervisor path, and every kill targets a pid or process
// group that a test recorded or that runs that exact path.
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

export const SUPERVISOR_PATH = path.join(
	path.dirname(path.dirname(fileURLToPath(import.meta.url))),
	"lib",
	"supervisor.mjs",
);

export function isAlive(pid) {
	try {
		process.kill(pid, 0);
		return true;
	} catch (err) {
		return err.code === "EPERM";
	}
}

// supervisors lists running supervisors of this checkout with the bridge pid
// on their command line.
export function supervisors() {
	const ps = spawnSync("ps", ["-axo", "pid=,pgid=,ppid=,command="], {
		encoding: "utf8",
	});
	const found = [];
	for (const line of ps.stdout.split("\n")) {
		const m = /^\s*(\d+)\s+(\d+)\s+(\d+)\s+(.*)$/.exec(line);
		if (!m || !m[4].includes(` ${SUPERVISOR_PATH} `)) {
			continue;
		}
		const bridge = /--bridge-pid (\d+)/.exec(m[4]);
		found.push({
			pid: Number(m[1]),
			pgid: Number(m[2]),
			ppid: Number(m[3]),
			bridgePid: bridge ? Number(bridge[1]) : 0,
		});
	}
	return found;
}

// orphans are supervisors whose bridge is gone.
export function orphans() {
	return supervisors().filter(
		(s) => s.ppid === 1 || !(s.bridgePid > 0) || !isAlive(s.bridgePid),
	);
}

// killGroups kills the process groups of the given supervisors. A
// supervisor leads its own group, so pgid equals its pid; anything else is
// left alone.
export function killGroups(list) {
	for (const s of list) {
		if (s.pgid === s.pid) {
			try {
				process.kill(-s.pgid, "SIGKILL");
			} catch {
				// already gone
			}
		}
	}
}

export function killPids(pids) {
	for (const pid of pids) {
		if (pid > 0) {
			try {
				process.kill(pid, "SIGKILL");
			} catch {
				// already gone
			}
		}
	}
}

// settle waits up to ms for select() to return an empty list and returns
// what is left.
export async function settle(select, ms) {
	const end = Date.now() + ms;
	let left = select();
	while (left.length > 0 && Date.now() < end) {
		await new Promise((r) => setTimeout(r, 100));
		left = select();
	}
	return left;
}

// browserProcesses lists running processes of the browser binary at
// browserPath (the pinned build the tests were given).
export function browserProcesses(browserPath) {
	if (!browserPath) {
		return [];
	}
	try {
		browserPath = fs.realpathSync(browserPath);
	} catch {
		// keep the path as given
	}
	const ps = spawnSync("ps", ["-axo", "pid=,pgid=,ppid=,command="], {
		encoding: "utf8",
	});
	const found = [];
	for (const line of ps.stdout.split("\n")) {
		const m = /^\s*(\d+)\s+(\d+)\s+(\d+)\s+(.*)$/.exec(line);
		if (m && m[4].startsWith(browserPath)) {
			found.push({ pid: Number(m[1]), pgid: Number(m[2]), ppid: Number(m[3]) });
		}
	}
	return found;
}
