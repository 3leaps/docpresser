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
			let pathname;
			try {
				pathname = decodeURIComponent(
					new URL(req.url, "http://127.0.0.1").pathname,
				);
			} catch {
				res.writeHead(400, headers);
				res.end();
				return;
			}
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

// writePage writes the page around a script: index.html loads the script as a
// module, and nonce.mjs holds the run's nonce for the result transport. Result
// lines reach the bridge through the __jsHost binding, which the bridge adds
// before navigation. Policy violations are not reported by the page at all:
// the bridge takes them from the browser's own issue reports (see
// cspViolation), which page script can neither forge nor suppress.
export function writePage(siteDir, script, nonce) {
	fs.writeFileSync(
		path.join(siteDir, "index.html"),
		`<!doctype html>\n<meta charset="utf-8">\n<script type="module" src="${script}"></script>\n`,
	);
	fs.writeFileSync(
		path.join(siteDir, "nonce.mjs"),
		`export const nonce = ${JSON.stringify(nonce)};\n`,
	);
}

// cspViolation maps a DevTools Audits issue to a policy-violation record, or
// returns null for other issues. Chromium reports, for example:
//   wasm compile:  violatedDirective "script-src", type kWasmEvalViolation
//   eval:          violatedDirective "script-src", type kEvalViolation
//   node: import:  violatedDirective "script-src-elem", type kURLViolation,
//                  blockedURL "node"
export function cspViolation(issue) {
	if (!issue || issue.code !== "ContentSecurityPolicyIssue") {
		return null;
	}
	const d = issue.details?.contentSecurityPolicyIssueDetails || {};
	return {
		directive: String(d.violatedDirective ?? ""),
		type: String(d.contentSecurityPolicyViolationType ?? ""),
		blocked: d.blockedURL === undefined ? null : String(d.blockedURL),
		disposition: d.isReportOnly === false ? "enforce" : "report",
	};
}
