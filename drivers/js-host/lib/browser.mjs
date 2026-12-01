// Browser-environment helpers for the js-host bridge: the case site server
// and a minimal Chrome DevTools Protocol client over --remote-debugging-pipe.
// Both run in the driver process; neither runs page code.
import fs from "node:fs";
import http from "node:http";
import path from "node:path";

// Content-Security-Policy header of each browser environment, exactly.
export const CSP_HEADERS = {
	"browser-strict-csp": "default-src 'none'; script-src 'self'",
	"browser-csp-wasm":
		"default-src 'none'; script-src 'self' 'wasm-unsafe-eval'",
};

// Browser command-line flags, after the binary. The profile directory and the
// initial about:blank page are appended per run.
export const BROWSER_FLAGS = [
	"--headless",
	"--remote-debugging-pipe",
	"--no-first-run",
	"--no-default-browser-check",
	"--disable-extensions",
	"--disable-background-networking",
	"--disable-component-update",
	"--disable-default-apps",
	"--disable-sync",
];

const TYPES = {
	".html": "text/html; charset=utf-8",
	".js": "text/javascript; charset=utf-8",
	".mjs": "text/javascript; charset=utf-8",
};

// startSiteServer serves the regular files directly under siteDir and its
// subdirectories on 127.0.0.1 (ephemeral port), each response carrying the
// exact Content-Security-Policy header. It records every requested path.
export function startSiteServer(siteDir, csp) {
	const root = fs.realpathSync(siteDir);
	const requests = [];
	const server = http.createServer((req, res) => {
		requests.push(req.url);
		const headers = {
			"Content-Security-Policy": csp,
			"Cache-Control": "no-store",
			"X-Content-Type-Options": "nosniff",
		};
		let file = null;
		if (req.method === "GET" || req.method === "HEAD") {
			const pathname = decodeURIComponent(
				new URL(req.url, "http://127.0.0.1").pathname,
			);
			const candidate = path.resolve(root, `.${pathname}`);
			try {
				if (
					candidate.startsWith(`${root}${path.sep}`) &&
					fs.realpathSync(candidate) === candidate &&
					fs.lstatSync(candidate).isFile()
				) {
					file = candidate;
				}
			} catch {
				file = null;
			}
		}
		if (file === null) {
			res.writeHead(404, headers);
			res.end();
			return;
		}
		headers["Content-Type"] =
			TYPES[path.extname(file)] || "application/octet-stream";
		res.writeHead(200, headers);
		res.end(req.method === "HEAD" ? undefined : fs.readFileSync(file));
	});
	return new Promise((resolve, reject) => {
		server.once("error", reject);
		server.listen(0, "127.0.0.1", () => {
			resolve({
				port: server.address().port,
				requests,
				close: () =>
					new Promise((done) => {
						server.closeAllConnections?.();
						server.close(() => done());
					}),
			});
		});
	});
}

// Cdp speaks the DevTools protocol over a pair of streams: NUL-terminated
// JSON messages, commands answered by id, everything else an event.
export class Cdp {
	constructor(toBrowser, fromBrowser) {
		this.toBrowser = toBrowser;
		this.nextId = 0;
		this.pending = new Map();
		this.events = [];
		this.listeners = [];
		this.closed = false;
		let buffer = "";
		fromBrowser.on("data", (chunk) => {
			buffer += chunk.toString("utf8");
			let end = buffer.indexOf("\0");
			while (end >= 0) {
				const text = buffer.slice(0, end);
				buffer = buffer.slice(end + 1);
				end = buffer.indexOf("\0");
				let message;
				try {
					message = JSON.parse(text);
				} catch {
					continue;
				}
				if (message.id !== undefined && this.pending.has(message.id)) {
					const { resolve, reject } = this.pending.get(message.id);
					this.pending.delete(message.id);
					if (message.error) {
						reject(new Error(`protocol error ${message.error.code}`));
					} else {
						resolve(message.result || {});
					}
				} else if (message.method) {
					this.events.push(message);
					for (const listener of this.listeners) {
						listener(message);
					}
				}
			}
		});
		const fail = () => {
			this.closed = true;
			for (const { reject } of this.pending.values()) {
				reject(new Error("protocol pipe closed"));
			}
			this.pending.clear();
		};
		fromBrowser.on("close", fail);
		fromBrowser.on("error", fail);
		toBrowser.on("error", fail);
	}

	send(method, params = {}, sessionId = undefined) {
		if (this.closed) {
			return Promise.reject(new Error("protocol pipe closed"));
		}
		const id = ++this.nextId;
		const message = { id, method, params };
		if (sessionId) {
			message.sessionId = sessionId;
		}
		return new Promise((resolve, reject) => {
			this.pending.set(id, { resolve, reject });
			this.toBrowser.write(`${JSON.stringify(message)}\0`);
		});
	}

	onEvent(listener) {
		this.listeners.push(listener);
	}
}

// pageFiles writes the page around a script: index.html loads the violation
// listener (a classic script) and then the script as a module. Both report
// through the __jsHost binding, which the bridge adds before navigation; the
// listener tags its lines JSHOSTV:<nonce>:, results are tagged JSHOST:<nonce>:.
export function writePage(siteDir, script, nonce) {
	fs.writeFileSync(
		path.join(siteDir, "index.html"),
		`<!doctype html>\n<meta charset="utf-8">\n<script src="listener.js"></script>\n<script type="module" src="${script}"></script>\n`,
	);
	fs.writeFileSync(
		path.join(siteDir, "listener.js"),
		`(() => {
	const report = globalThis.__jsHost;
	const stringify = JSON.stringify;
	document.addEventListener("securitypolicyviolation", (e) => {
		report("JSHOSTV:${nonce}:" + stringify({ directive: e.effectiveDirective, blocked: e.blockedURI, disposition: e.disposition }));
	});
})();
`,
	);
	fs.writeFileSync(
		path.join(siteDir, "nonce.mjs"),
		`export const nonce = ${JSON.stringify(nonce)};\n`,
	);
}
