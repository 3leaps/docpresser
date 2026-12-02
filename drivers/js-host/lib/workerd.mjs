// Edge-isolate helpers for the js-host bridge: the generated workerd
// configuration and the worker entry modules. They run in the driver process;
// workerd runs the worker.
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";

// The compatibility date every edge-isolate run uses, and its compatibility
// flags (none: in particular, not nodejs_compat). At this date workerd
// provides some node: modules by default, including a node:fs backed by its
// own virtual file system, which cannot reach the host's files.
export const WORKERD_COMPATIBILITY_DATE = "2026-11-01";
export const WORKERD_COMPATIBILITY_FLAGS = [];

// The main module of a case or load probe: it hands the run's nonce (sent in
// the request) to the transport, then imports the shim, and answers with the
// shim's result line. Everything the response path uses is captured when this
// module is evaluated, before any subject code loads, so a subject that
// replaces Response cannot rewrite the answer.
export const CASE_INDEX = `import { setNonce, takeOutput } from "./transport.mjs";
const ResponseClass = Response;
export default {
	async fetch(request) {
		setNonce(request.headers.get("x-js-host-nonce") ?? "");
		await import("./shim.mjs");
		return new ResponseClass(takeOutput());
	},
};
`;

// The main module of a control: the control reports through __jsHost.
export const CONTROL_INDEX = `let output = "";
const ResponseClass = Response;
export default {
	async fetch() {
		globalThis.__jsHost = (line) => {
			output += \`\${line}\\n\`;
		};
		await import("./control.mjs");
		return new ResponseClass(output);
	},
};
`;

const KINDS = {
	".mjs": "esModule",
	".js": "esModule",
	".json": "json",
	".wasm": "wasm",
	".txt": "text",
};

// moduleName accepts a relative module path of plain segments only.
function moduleName(rel) {
	if (
		!/^[A-Za-z0-9_][A-Za-z0-9._-]*(\/[A-Za-z0-9_][A-Za-z0-9._-]*)*$/.test(rel)
	) {
		return null;
	}
	return rel;
}

function listFiles(root, dir = root, out = []) {
	for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
		const full = path.join(dir, entry.name);
		if (entry.isDirectory()) {
			listFiles(root, full, out);
		} else if (entry.isFile()) {
			out.push(path.relative(root, full).split(path.sep).join("/"));
		} else {
			throw new Error(`not a regular file: ${path.relative(root, full)}`);
		}
	}
	return out;
}

// writeWorkerdConfig writes config.capnp for the worker whose files are in
// siteDir (main module first, every other file a module named by its path),
// listening on the unix socket socketPath. It returns the config's sha256,
// or throws when a file cannot be a module.
export function writeWorkerdConfig(dir, siteDir, main, socketPath) {
	const files = listFiles(siteDir).sort();
	const ordered = [main, ...files.filter((f) => f !== main)];
	const modules = ordered.map((rel) => {
		const name = moduleName(rel);
		if (name === null) {
			throw new Error(`file name not usable as a module: ${rel}`);
		}
		const kind = KINDS[path.extname(rel)] || "data";
		// Cap'n Proto resolves an absolute embed path against its import root,
		// so embed paths are relative to the configuration file.
		const file = path
			.relative(dir, path.join(siteDir, rel))
			.split(path.sep)
			.join("/");
		return `(name = ${JSON.stringify(name)}, ${kind} = embed ${JSON.stringify(file)})`;
	});
	if (!/^[^"\\\n]+$/.test(socketPath)) {
		throw new Error("socket path not usable");
	}
	const flags = WORKERD_COMPATIBILITY_FLAGS.map((f) => JSON.stringify(f)).join(
		", ",
	);
	const text = `using Workerd = import "/workerd/workerd.capnp";
const config :Workerd.Config = (
  services = [ (name = "main", worker = .worker) ],
  sockets = [ (name = "http", address = ${JSON.stringify(`unix:${socketPath}`)}, http = (), service = "main") ],
);
const worker :Workerd.Worker = (
  modules = [
    ${modules.join(",\n    ")}
  ],
  compatibilityDate = ${JSON.stringify(WORKERD_COMPATIBILITY_DATE)},
  compatibilityFlags = [${flags}],
);
`;
	const configPath = path.join(dir, "config.capnp");
	fs.writeFileSync(configPath, text);
	return {
		configPath,
		sha256: crypto.createHash("sha256").update(text).digest("hex"),
	};
}
