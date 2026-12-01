// Host shim: copied into each case directory and run by the host runtime.
//
// It uses only ECMAScript globals available in every supported host (no
// `node:` imports, no filesystem, no network). It imports the subject entry,
// runs one operation on the input module, and reports one result line:
//
//   JSHOST:<nonce>:<json>
//
// The bridge reads exactly one line with its per-case nonce and ignores any
// other output, so a subject that writes to the console cannot forge or hide
// the result by accident.
import { mode, nonce, operation } from "./case.mjs";

const OPERATIONS = { project_jcs: "projectJcs" };

function emit(obj) {
	console.log(`JSHOST:${nonce}:${JSON.stringify(obj)}`);
}

function errorClass(err) {
	try {
		if (
			err !== null &&
			typeof err === "object" &&
			typeof err.name === "string"
		) {
			return err.name;
		}
		return `non-Error ${typeof err}`;
	} catch {
		return "unprintable";
	}
}

function errorMessage(err) {
	try {
		const msg =
			err !== null && typeof err === "object" && "message" in err
				? String(err.message)
				: String(err);
		return msg.slice(0, 500);
	} catch {
		return "";
	}
}

function runtimeFacts() {
	const g = globalThis;
	if (
		typeof g.Bun !== "undefined" &&
		g.Bun &&
		typeof g.Bun.version === "string"
	) {
		return { name: "bun", version: g.Bun.version };
	}
	if (
		typeof g.Deno !== "undefined" &&
		g.Deno &&
		g.Deno.version &&
		typeof g.Deno.version.deno === "string"
	) {
		return {
			name: "deno",
			version: g.Deno.version.deno,
			v8: g.Deno.version.v8,
		};
	}
	if (
		typeof g.process !== "undefined" &&
		g.process &&
		g.process.versions &&
		typeof g.process.versions.node === "string"
	) {
		return {
			name: "node",
			version: g.process.versions.node,
			v8: g.process.versions.v8,
		};
	}
	return { name: "unknown", version: "" };
}

function toBase64(bytes) {
	let bin = "";
	for (let i = 0; i < bytes.length; i += 0x8000) {
		bin += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000));
	}
	return btoa(bin);
}

function fromBase64(text) {
	const bin = atob(text);
	const out = new Uint8Array(bin.length);
	for (let i = 0; i < bin.length; i++) {
		out[i] = bin.charCodeAt(i);
	}
	return out;
}

let entry = null;
try {
	entry = await import("./subject/entry.mjs");
} catch (err) {
	emit({
		phase: "load",
		ok: false,
		error_class: errorClass(err),
		message: errorMessage(err),
	});
}

if (entry !== null) {
	if (mode === "describe") {
		try {
			emit({
				phase: "describe",
				ok: true,
				describe: entry.describe(),
				runtime: runtimeFacts(),
			});
		} catch (err) {
			emit({
				phase: "describe",
				ok: false,
				error_class: errorClass(err),
				message: errorMessage(err),
			});
		}
	} else {
		const fn = entry[OPERATIONS[operation]];
		if (typeof fn !== "function") {
			emit({ phase: "run", ok: false, missing_operation: operation });
		} else {
			const { inputBase64 } = await import("./input.mjs");
			const input = fromBase64(inputBase64);
			try {
				const result = await fn(input);
				if (
					result &&
					result.ok === true &&
					result.bytes instanceof Uint8Array
				) {
					emit({
						phase: "run",
						ok: true,
						output_base64: toBase64(result.bytes),
					});
				} else if (
					result &&
					result.ok === false &&
					typeof result.code === "string"
				) {
					const reply = { phase: "run", ok: false, code: result.code };
					if (typeof result.limit === "string") {
						reply.limit = result.limit;
					}
					emit(reply);
				} else {
					emit({ phase: "run", ok: false, bad_result: true });
				}
			} catch (err) {
				emit({
					phase: "run",
					threw: true,
					error_class: errorClass(err),
					message: errorMessage(err),
				});
			}
		}
	}
}
