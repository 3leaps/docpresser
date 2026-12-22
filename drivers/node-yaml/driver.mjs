#!/usr/bin/env node
// Standalone Node.js subject driver implementing docpresser-driver/v0.

import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const PROTOCOL_VERSION = "docpresser-driver/v0";
const BENCH_MAX_INPUT_BYTES = 8 * 1024 * 1024;

// engine is { ok: true, api, version } for a loaded js-yaml, or
// { ok: false, error } with whatever value the load threw (which may be falsy).
// It is loaded once, with the same ESM import every YAML case uses, so the
// handshake only succeeds for an engine that actually loads.
let engine = { ok: false, error: new Error("js-yaml not loaded yet") };

// describeError renders any thrown value, including non-Error and falsy ones.
function describeError(err) {
	try {
		if (err instanceof Error) {
			return err.message || err.name;
		}
		return `non-Error value thrown: ${String(err)}`;
	} catch {
		return "unprintable value thrown";
	}
}

function packageVersion(entryPath, name = "js-yaml") {
	let dir = path.dirname(entryPath);
	for (;;) {
		const candidate = path.join(dir, "package.json");
		if (fs.existsSync(candidate)) {
			const pkg = JSON.parse(fs.readFileSync(candidate, "utf8"));
			if (pkg.name === name && typeof pkg.version === "string") {
				return pkg.version;
			}
		}
		const parent = path.dirname(dir);
		if (parent === dir) {
			return "";
		}
		dir = parent;
	}
}

async function loadEngine() {
	try {
		const mod = await import("js-yaml");
		const api = typeof mod.loadAll === "function" ? mod : mod.default;
		if (!api || typeof api.loadAll !== "function") {
			throw new Error("js-yaml does not export loadAll");
		}
		const version = packageVersion(
			fileURLToPath(import.meta.resolve("js-yaml")),
		);
		if (!version) {
			throw new Error("cannot read the js-yaml package version");
		}
		return { ok: true, api, version };
	} catch (error) {
		return { ok: false, error };
	}
}

function subjectVersion() {
	const v = engine.ok ? engine.version : "unavailable";
	return `js-yaml ${v} (node ${process.version})`;
}

function canonicalizeJCSValue(val) {
	if (val === null || typeof val === "boolean") {
		return JSON.stringify(val);
	}
	if (typeof val === "number") {
		if (!Number.isFinite(val)) {
			throw new Error("non_finite_number");
		}
		if (Object.is(val, -0)) {
			return "0";
		}
		return JSON.stringify(val);
	}
	if (typeof val === "string") {
		return JSON.stringify(val);
	}
	if (Array.isArray(val)) {
		return "[" + val.map((item) => canonicalizeJCSValue(item)).join(",") + "]";
	}
	if (typeof val === "object") {
		const keys = Object.keys(val).sort();
		const parts = keys.map(
			(k) => JSON.stringify(k) + ":" + canonicalizeJCSValue(val[k]),
		);
		return "{" + parts.join(",") + "}";
	}
	throw new Error("unsupported_jcs_type");
}

function parseBenchCount(raw, name, lower, upper) {
	if (!/^(0|[1-9][0-9]*)$/.test(raw)) {
		throw new Error(`${name} must be an integer`);
	}
	const value = Number(raw);
	if (!Number.isSafeInteger(value) || value < lower || value > upper) {
		throw new Error(`${name} must be in ${lower}..=${upper}`);
	}
	return value;
}

function validateBenchString(value) {
	for (const ch of value) {
		const code = ch.codePointAt(0);
		if (code !== 10 && (code < 32 || code > 126)) {
			throw new Error("benchmark strings must be plain ASCII");
		}
	}
	if (value.includes("<") || value.includes(">")) {
		throw new Error("benchmark strings must not contain HTML delimiters");
	}
}

function normalizedBenchJson(value, ancestors = new Set()) {
	if (value === null || typeof value === "boolean") {
		return JSON.stringify(value);
	}
	if (typeof value === "number") {
		if (!Number.isSafeInteger(value)) {
			throw new Error("benchmark numbers must be small integers");
		}
		return JSON.stringify(value);
	}
	if (typeof value === "string") {
		validateBenchString(value);
		return JSON.stringify(value);
	}
	if (Array.isArray(value)) {
		if (ancestors.has(value)) {
			throw new Error("benchmark values must not contain aliases or cycles");
		}
		ancestors.add(value);
		try {
			return `[${value.map((item) => normalizedBenchJson(item, ancestors)).join(",")}]`;
		} finally {
			ancestors.delete(value);
		}
	}
	if (typeof value === "object") {
		if (ancestors.has(value)) {
			throw new Error("benchmark values must not contain aliases or cycles");
		}
		ancestors.add(value);
		try {
			const keys = Object.keys(value).sort();
			return `{${keys
				.map((key) => {
					validateBenchString(key);
					return `${JSON.stringify(key)}:${normalizedBenchJson(value[key], ancestors)}`;
				})
				.join(",")}}`;
		} finally {
			ancestors.delete(value);
		}
	}
	throw new Error("benchmark fixture has an unsupported value type");
}

function benchDigest(value) {
	const normalized = normalizedBenchJson(value);
	return crypto.createHash("sha256").update(normalized, "utf8").digest("hex");
}

function readBoundedStdin(maxBytes) {
	const chunks = [];
	let total = 0;
	const scratch = Buffer.allocUnsafe(Math.min(65536, maxBytes + 1));
	for (;;) {
		const remaining = maxBytes + 1 - total;
		if (remaining === 0) {
			break;
		}
		const read = fs.readSync(
			0,
			scratch,
			0,
			Math.min(scratch.length, remaining),
			null,
		);
		if (read === 0) {
			break;
		}
		chunks.push(Buffer.from(scratch.subarray(0, read)));
		total += read;
	}
	if (total > maxBytes) {
		throw new Error(`benchmark input must be in 1..=${maxBytes} bytes`);
	}
	return Buffer.concat(chunks, total);
}

async function runBenchLoad(args) {
	const benchAt = args.indexOf("--bench-load");
	if (benchAt === -1) {
		return null;
	}
	const native =
		benchAt === 2 && args[0] === "--engine" && args[1] === "yamlprims-ts";
	if ((!native && benchAt !== 0) || benchAt + 3 !== args.length) {
		throw new Error("--bench-load requires WARMUPS ITERATIONS");
	}
	const warmups = parseBenchCount(args[benchAt + 1], "warmups", 0, 10);
	const iterations = parseBenchCount(args[benchAt + 2], "iterations", 1, 100);
	const input = readBoundedStdin(BENCH_MAX_INPUT_BYTES);
	if (input.length < 1) {
		throw new Error(
			`benchmark input must be in 1..=${BENCH_MAX_INPUT_BYTES} bytes`,
		);
	}
	let load, project, version;
	if (native) {
		const api = await import("@3leaps/yamlprims");
		const pin = packageVersion(
			fileURLToPath(import.meta.resolve("@3leaps/yamlprims")),
			"@3leaps/yamlprims",
		);
		if (pin !== "0.5.0") throw new Error("expected @3leaps/yamlprims 0.5.0");
		version = `@3leaps/yamlprims ${pin} (node ${process.version})`;
		load = () => api.loadBytes(input);
		project = (doc) => api.toPlain(doc.root);
	} else {
		engine = await loadEngine();
		if (!engine.ok) throw engine.error;
		const text = new TextDecoder("utf-8", { fatal: true }).decode(input);
		version = subjectVersion();
		load = () => engine.api.loadAll(text);
		project = (docs) => {
			if (docs.length !== 1)
				throw new Error(
					"benchmark input must contain exactly one YAML document",
				);
			return docs[0];
		};
	}
	let expectedDigest = null;
	const samples = [];
	for (let index = 0; index < warmups + iterations; index += 1) {
		const start = process.hrtime.bigint();
		let docs = load();
		const elapsed = process.hrtime.bigint() - start;
		let value = project(docs);
		const digest = benchDigest(value);
		if (expectedDigest === null) {
			expectedDigest = digest;
		} else if (digest !== expectedDigest) {
			throw new Error(
				"benchmark iterations produced inconsistent semantic values",
			);
		}
		if (index >= warmups) {
			if (elapsed <= 0n) {
				throw new Error("benchmark clock did not produce a positive sample");
			}
			samples.push(Number(elapsed));
		}
		value = undefined;
		docs = undefined;
	}
	return {
		samples_ns: samples,
		sha256: expectedDigest,
		version,
	};
}

function floatBitsHex(val) {
	if (Number.isNaN(val)) {
		return "7ff8000000000000";
	}
	const buf = Buffer.alloc(8);
	buf.writeDoubleBE(val, 0);
	return buf.toString("hex");
}

function toNotation(val) {
	if (val === null || val === undefined) {
		return { t: "null" };
	}
	if (typeof val === "boolean") {
		return { t: "bool", v: val };
	}
	if (typeof val === "number") {
		if (Number.isInteger(val)) {
			return { t: "int", v: String(val) };
		}
		return { bits: floatBitsHex(val), t: "float" };
	}
	if (typeof val === "string") {
		return { t: "str", v: val };
	}
	if (Array.isArray(val)) {
		return { items: val.map((x) => toNotation(x)), t: "seq" };
	}
	if (typeof val === "object") {
		const entries = Object.entries(val).map(([k, v]) => [
			toNotation(k),
			toNotation(v),
		]);
		return { entries, t: "map" };
	}
	return { t: "str", v: String(val) };
}

async function main() {
	const args = process.argv.slice(2);
	if (args.includes("--bench-load")) {
		try {
			const result = await runBenchLoad(args);
			process.stdout.write(JSON.stringify(result) + "\n");
		} catch (error) {
			process.stderr.write(
				`node-yaml driver: benchmark failed: ${describeError(error)}\n`,
			);
			process.exitCode = 2;
		}
		return;
	}

	engine = await loadEngine();
	if (args.includes("--docpresser-handshake")) {
		if (!engine.ok) {
			const reason = describeError(engine.error).split("\n")[0];
			process.stderr.write(
				`node-yaml driver: js-yaml cannot be loaded: ${reason}\n`,
			);
			process.exit(2);
		}
		const resp = {
			version: PROTOCOL_VERSION,
			subject: "node-yaml",
			subject_version: subjectVersion(),
			language: "javascript",
			engine: "node-js-yaml",
			formats: ["yaml", "json", "jcs"],
			operations: ["load_value", "project_jcs"],
		};
		process.stdout.write(JSON.stringify(resp) + "\n");
		return;
	}
	const rawReq = fs.readFileSync(0, "utf8");
	const req = JSON.parse(rawReq);
	const caseId = req.case_id || "";
	const inputBuf = Buffer.from(req.input_base64 || "", "base64");
	const text = inputBuf.toString("utf8");

	if (
		req.operation &&
		req.operation !== "load_value" &&
		req.operation !== "project_jcs"
	) {
		process.stdout.write(
			JSON.stringify({
				version: PROTOCOL_VERSION,
				case_id: caseId,
				subject: "node-yaml",
				subject_version: subjectVersion(),
				status: "unsupported",
				error_code: "unsupported_operation",
			}) + "\n",
		);
		return;
	}

	if (req.operation === "project_jcs") {
		try {
			const parsed = JSON.parse(text);
			const canonical = canonicalizeJCSValue(parsed);
			const canonicalBytes = Buffer.from(canonical, "utf8");
			const digest = crypto
				.createHash("sha256")
				.update(canonicalBytes)
				.digest("hex");
			process.stdout.write(
				JSON.stringify({
					version: PROTOCOL_VERSION,
					case_id: caseId,
					subject: "node-yaml",
					subject_version: subjectVersion(),
					status: "ok",
					canonical_value: canonical,
					output_sha256: digest,
					output_bytes: canonicalBytes.length,
					document_count: 1,
				}) + "\n",
			);
		} catch {
			process.stdout.write(
				JSON.stringify({
					version: PROTOCOL_VERSION,
					case_id: caseId,
					subject: "node-yaml",
					subject_version: subjectVersion(),
					status: "error",
					error_phase: "syntax",
					error_code: "jcs_error",
				}) + "\n",
			);
		}
		return;
	}

	if (!engine.ok) {
		process.stdout.write(
			JSON.stringify({
				version: PROTOCOL_VERSION,
				case_id: caseId,
				subject: "node-yaml",
				subject_version: subjectVersion(),
				status: "unsupported",
				error_code: "missing_js_yaml",
			}) + "\n",
		);
		return;
	}
	try {
		const docs = engine.api.loadAll(text);
		const normDocs = (docs.length === 0 ? [null] : docs).map((d) =>
			toNotation(d),
		);
		const canonical = canonicalizeJCSValue(normDocs);
		const canonicalBytes = Buffer.from(canonical, "utf8");
		const digest = crypto
			.createHash("sha256")
			.update(canonicalBytes)
			.digest("hex");
		process.stdout.write(
			JSON.stringify({
				version: PROTOCOL_VERSION,
				case_id: caseId,
				subject: "node-yaml",
				subject_version: subjectVersion(),
				status: "ok",
				canonical_value: canonical,
				output_sha256: digest,
				output_bytes: canonicalBytes.length,
				document_count: normDocs.length,
			}) + "\n",
		);
	} catch (err) {
		const msg = String(err);
		if (msg.includes("ERR_MODULE_NOT_FOUND")) {
			process.stdout.write(
				JSON.stringify({
					version: PROTOCOL_VERSION,
					case_id: caseId,
					subject: "node-yaml",
					subject_version: subjectVersion(),
					status: "unsupported",
					error_code: "missing_js_yaml",
				}) + "\n",
			);
			return;
		}
		process.stdout.write(
			JSON.stringify({
				version: PROTOCOL_VERSION,
				case_id: caseId,
				subject: "node-yaml",
				subject_version: subjectVersion(),
				status: req.budgets ? "refused_bounded" : "error",
				error_phase: "syntax",
				error_code: "js_yaml_error",
			}) + "\n",
		);
	}
}

main();
