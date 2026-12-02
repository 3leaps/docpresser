// Package subjects: a subject.json may name a package archive (a gzipped tar,
// as npm pack writes) by file name and SHA-256. These tests build tiny
// archives here, offline, and check the digest gate, the confinement of the
// extraction and that an adapter entry reaches the package by relative path.
//
// The bundled package adapters (subjects/canonprims-ts, subjects/yamlprims-ts)
// need their archives, which are not in the repository: set
// JS_HOST_TEST_SUBJECTS to the directory that holds them. Without it those
// tests are skipped with that reason.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, test } from "node:test";
import { fileURLToPath } from "node:url";
import zlib from "node:zlib";

import { BridgeError, loadSubject } from "../lib/bridge.mjs";
import {
	loadPackage,
	MAX_UNPACKED_BYTES,
	PackageError,
	readEntries,
	writePackage,
} from "../lib/package.mjs";
import { message, record } from "./lines.mjs";
import { killGroups, orphans, settle } from "./processes.mjs";

after(async () => {
	const left = await settle(orphans, 3000);
	killGroups(left);
	assert.deepEqual(left, [], "orphaned js-host supervisors");
});

const DRIVER = path.join(
	path.dirname(path.dirname(fileURLToPath(import.meta.url))),
	"driver.mjs",
);
const SUBJECTS = process.env.JS_HOST_TEST_SUBJECTS || "";
const BROWSER = process.env.JS_HOST_TEST_BROWSER || "";
const WORKERD = process.env.JS_HOST_TEST_WORKERD || "";
const NO_SUBJECTS =
	!SUBJECTS &&
	"JS_HOST_TEST_SUBJECTS not set: the directory holding the package archives the bundled package subjects name";

function drive(args, stdin = "", env = process.env) {
	const r = spawnSync(process.execPath, [DRIVER, ...args], {
		input: stdin,
		encoding: "utf8",
		env,
	});
	return { code: r.status, stdout: r.stdout, stderr: r.stderr };
}

function request(input, extra = {}) {
	return JSON.stringify({
		version: "docpresser-driver/v0",
		case_id: "case-1",
		format: "json",
		operation: "project_jcs",
		input_base64: Buffer.from(input).toString("base64"),
		...extra,
	});
}

function sha256(bytes) {
	return crypto.createHash("sha256").update(bytes).digest("hex");
}

function tempDir(t, prefix) {
	const dir = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
	t.after(() => {
		// Extracted trees are read-only.
		for (const d of walkDirs(dir)) {
			fs.chmodSync(d, 0o700);
		}
		fs.rmSync(dir, { recursive: true, force: true });
	});
	return dir;
}

function walkDirs(dir) {
	const out = [dir];
	let stat;
	try {
		stat = fs.lstatSync(dir);
	} catch {
		return [];
	}
	if (!stat.isDirectory()) {
		return [];
	}
	fs.chmodSync(dir, 0o700);
	for (const name of fs.readdirSync(dir)) {
		const full = path.join(dir, name);
		if (fs.lstatSync(full).isDirectory()) {
			out.push(...walkDirs(full));
		}
	}
	return out;
}

// tarEntry builds one ustar header plus body. type is the tar type flag.
function tarEntry(
	name,
	{ body = "", type = "0", linkname = "", prefix = "" } = {},
) {
	const data = Buffer.from(body);
	const header = Buffer.alloc(512);
	header.write(name, 0, 100, "utf8");
	header.write("0000644\0", 100);
	header.write("0000000\0", 108);
	header.write("0000000\0", 116);
	header.write(`${data.length.toString(8).padStart(11, "0")}\0`, 124);
	header.write("00000000000\0", 136);
	header.write("        ", 148);
	header.write(type, 156);
	header.write(linkname, 157, 100, "utf8");
	header.write("ustar\0", 257);
	header.write("00", 263);
	header.write(prefix, 345, 155, "utf8");
	let sum = 0;
	for (const b of header) {
		sum += b;
	}
	header.write(`${sum.toString(8).padStart(6, "0")}\0 `, 148);
	const padded = Buffer.alloc(Math.ceil(data.length / 512) * 512);
	data.copy(padded);
	return Buffer.concat([header, padded]);
}

function paxEntry(record) {
	const body = (() => {
		// "<len> <record>\n", where len counts itself.
		let len = record.length + 3;
		while (`${len} ${record}\n`.length !== len) {
			len++;
		}
		return `${len} ${record}\n`;
	})();
	return tarEntry("PaxHeader", { body, type: "x" });
}

function tgz(...entries) {
	return zlib.gzipSync(Buffer.concat([...entries, Buffer.alloc(1024)]));
}

const LIB_SOURCE = `export const greeting = "hello from the package";\n`;

function goodArchive() {
	return tgz(
		tarEntry("package/package.json", {
			body: JSON.stringify({ name: "tiny", version: "1.0.0", type: "module" }),
		}),
		tarEntry("package/dist/", { type: "5" }),
		tarEntry("package/dist/lib.js", { body: LIB_SOURCE }),
	);
}

const ENTRY = `import { greeting } from "./package/dist/lib.js";
export function describe() { return { id: "pkg-subject", version: "1.0.0" }; }
export function projectJcs(input, options) {
	const profile = options?.profile ?? "";
	if (profile === "limit") return { ok: false, code: "too_deep", limit: "max_depth" };
	const bytes = new TextEncoder().encode("1");
	if (profile === "docs0") return { ok: true, bytes, documents: 0 };
	if (profile === "docs3") return { ok: true, bytes, documents: 3 };
	if (profile === "docs-neg") return { ok: true, bytes, documents: -1 };
	if (profile === "docs-frac") return { ok: true, bytes, documents: 1.5 };
	if (profile === "docs-str") return { ok: true, bytes, documents: "2" };
	if (profile === "docs-big") return { ok: true, bytes, documents: 2 ** 60 };
	if (profile === "docs-getter") return { ok: true, bytes, get documents() { throw new Error("no"); } };
	return { ok: true, bytes: new TextEncoder().encode(JSON.stringify(greeting + "|" + profile)) };
}
export function projectIjson() { return { ok: true, bytes: new TextEncoder().encode("{}") }; }
`;

const PROFILES = [
	"p1",
	"limit",
	"docs0",
	"docs3",
	"docs-neg",
	"docs-frac",
	"docs-str",
	"docs-big",
	"docs-getter",
];

// packageSubject writes a subject adapter naming an archive, and the archive
// in its own packages directory. It returns both directories.
function packageSubject(t, archive, manifest = {}) {
	const root = tempDir(t, "js-host-pkg-");
	const dir = path.join(root, "subject");
	const packages = path.join(root, "packages");
	fs.mkdirSync(dir);
	fs.mkdirSync(packages);
	fs.writeFileSync(path.join(packages, "tiny-1.0.0.tgz"), archive);
	fs.writeFileSync(path.join(dir, "entry.mjs"), ENTRY);
	fs.writeFileSync(
		path.join(dir, "subject.json"),
		JSON.stringify({
			id: "pkg-subject",
			version: "1.0.0",
			entry: "entry.mjs",
			formats: ["json"],
			operations: ["project_jcs", "project_ijson"],
			profiles: PROFILES,
			package: {
				file: "tiny-1.0.0.tgz",
				sha256: sha256(archive),
				source: { name: "tiny", version: "1.0.0" },
			},
			codes: { too_deep: { phase: "limit", kind: "too_deep" } },
			...manifest,
		}),
	);
	return { dir, packages };
}

test("a package subject loads from its archive and answers by relative import", (t) => {
	const { dir, packages } = packageSubject(t, goodArchive());
	const hs = drive([
		"--subject",
		dir,
		"--env",
		"node",
		"--packages",
		packages,
		"--docpresser-handshake",
	]);
	assert.equal(hs.code, 0, hs.stderr);
	const facts = record(hs.stderr, "js-host-facts: ");
	assert.equal(facts.load.outcome, "loaded");
	assert.equal(facts.subject.package.file.value, "tiny-1.0.0.tgz");
	assert.equal(facts.subject.package.sha256.value, sha256(goodArchive()));
	assert.equal(facts.subject.package.sha256.provenance, "bridge-observed");
	assert.equal(facts.subject.package.files.value, 2);
	assert.deepEqual(facts.subject.package.source.value, {
		name: "tiny",
		version: "1.0.0",
	});
	assert.deepEqual(facts.subject.profiles.value, PROFILES);

	const r = drive(
		["--subject", dir, "--env", "node", "--packages", packages],
		request("1", { profile: "p1" }),
	);
	assert.equal(r.code, 0, r.stderr);
	const response = JSON.parse(r.stdout);
	assert.equal(response.status, "ok");
	assert.equal(response.canonical_value, '"hello from the package|p1"');
});

test("an undeclared request profile is unsupported; no profile reaches the subject as empty", (t) => {
	const { dir, packages } = packageSubject(t, goodArchive());
	const args = ["--subject", dir, "--env", "node", "--packages", packages];
	const other = drive(args, request("1", { profile: "p2" }));
	assert.equal(other.code, 0, other.stderr);
	const response = JSON.parse(other.stdout);
	assert.equal(response.status, "unsupported");
	assert.equal(response.error_code, "unsupported_profile");
	const none = drive(args, request("1"));
	assert.equal(none.code, 0, none.stderr);
	assert.equal(
		JSON.parse(none.stdout).canonical_value,
		'"hello from the package|"',
	);
});

test("a subject's document count is reported when it is a valid count", (t) => {
	const { dir, packages } = packageSubject(t, goodArchive());
	const args = ["--subject", dir, "--env", "node", "--packages", packages];
	for (const [profile, expected] of [
		["docs3", 3],
		["docs0", undefined],
		["docs-neg", 1],
		["docs-frac", 1],
		["docs-str", 1],
		["docs-big", 1],
		["docs-getter", 1],
	]) {
		const r = drive(args, request("1", { profile }));
		assert.equal(r.code, 0, r.stderr);
		const response = JSON.parse(r.stdout);
		assert.equal(response.status, "ok", profile);
		assert.equal(response.document_count, expected, profile);
		assert.equal("document_count" in response, expected !== undefined, profile);
	}
});

test("profiles listed per operation gate each operation separately", (t) => {
	const { dir, packages } = packageSubject(t, goodArchive(), {
		profiles: { project_jcs: ["p1"] },
	});
	const args = ["--subject", dir, "--env", "node", "--packages", packages];
	const jcs = drive(args, request("1", { profile: "p1" }));
	assert.equal(jcs.code, 0, jcs.stderr);
	assert.equal(JSON.parse(jcs.stdout).status, "ok");
	const ijson = drive(
		args,
		request("1", { profile: "p1", operation: "project_ijson" }),
	);
	assert.equal(ijson.code, 0, ijson.stderr);
	assert.equal(JSON.parse(ijson.stdout).error_code, "unsupported_profile");
	for (const profiles of [
		{ load_value: ["p1"] },
		{ project_jcs: "p1" },
		{ project_jcs: [""] },
		null,
		"p1",
		[1],
	]) {
		const manifest = JSON.parse(
			fs.readFileSync(path.join(dir, "subject.json")),
		);
		fs.writeFileSync(
			path.join(dir, "subject.json"),
			JSON.stringify({ ...manifest, profiles }),
		);
		assert.throws(
			() => loadSubject(dir, { packages }),
			(err) =>
				err instanceof BridgeError &&
				/^subject\.json: profiles/.test(err.message),
			JSON.stringify(profiles),
		);
	}
});

test("a limit-phase code is answered as refused_bounded", (t) => {
	const { dir, packages } = packageSubject(t, goodArchive());
	const r = drive(
		["--subject", dir, "--env", "node", "--packages", packages],
		request("1", { profile: "limit" }),
	);
	assert.equal(r.code, 0, r.stderr);
	const response = JSON.parse(r.stdout);
	assert.equal(response.status, "refused_bounded");
	assert.equal(response.error_phase, "limit");
	assert.equal(response.error_code, "too_deep");
});

test("project_ijson runs the subject's projectIjson", (t) => {
	const { dir, packages } = packageSubject(t, goodArchive());
	const r = drive(
		["--subject", dir, "--env", "node", "--packages", packages],
		request("1", { operation: "project_ijson" }),
	);
	assert.equal(r.code, 0, r.stderr);
	assert.equal(JSON.parse(r.stdout).canonical_value, "{}");
});

test("an archive that does not match its digest is refused before any host runs", (t) => {
	const { dir, packages } = packageSubject(t, goodArchive());
	// Same name, different bytes.
	fs.writeFileSync(
		path.join(packages, "tiny-1.0.0.tgz"),
		tgz(
			tarEntry("package/dist/lib.js", { body: "export const greeting = 1;\n" }),
		),
	);
	const r = drive([
		"--subject",
		dir,
		"--env",
		"node",
		"--packages",
		packages,
		"--docpresser-handshake",
	]);
	assert.equal(r.code, 2, r.stderr);
	assert.equal(r.stdout, "");
	const m = message(r.stderr, "the package archive does not match its digest");
	assert.equal(m.detail.package, "tiny-1.0.0.tgz");
	assert.notEqual(m.detail.actual, m.detail.expected);
	assert.ok(!r.stderr.includes("js-host-facts: "), "no host may run");
});

test("a package subject needs an absolute --packages directory", (t) => {
	const { dir, packages } = packageSubject(t, goodArchive());
	for (const args of [
		[],
		["--packages", path.relative(process.cwd(), packages)],
	]) {
		const r = drive([
			"--subject",
			dir,
			"--env",
			"node",
			...args,
			"--docpresser-handshake",
		]);
		assert.equal(r.code, 2, r.stderr);
		message(r.stderr, "the subject names a package archive");
	}
});

test("package declarations that are not a plain archive name and digest are refused", (t) => {
	const { dir, packages } = packageSubject(t, goodArchive());
	const manifest = JSON.parse(fs.readFileSync(path.join(dir, "subject.json")));
	for (const pkg of [
		{ ...manifest.package, file: "../tiny-1.0.0.tgz" },
		{ ...manifest.package, file: "sub/tiny-1.0.0.tgz" },
		{ ...manifest.package, file: "tiny-1.0.0.tar" },
		{ ...manifest.package, sha256: manifest.package.sha256.toUpperCase() },
		{ ...manifest.package, sha256: "" },
		{ ...manifest.package, source: { commit: 1 } },
		{ ...manifest.package, source: ["x"] },
		null,
	]) {
		fs.writeFileSync(
			path.join(dir, "subject.json"),
			JSON.stringify({ ...manifest, package: pkg }),
		);
		assert.throws(
			() => loadSubject(dir, { packages }),
			(err) =>
				err instanceof BridgeError &&
				err.exitCode === 2 &&
				/^subject\.json: package must/.test(err.message),
			JSON.stringify(pkg),
		);
	}
});

test("a subject directory with its own package entry is refused", (t) => {
	const { dir, packages } = packageSubject(t, goodArchive());
	fs.mkdirSync(path.join(dir, "package"));
	assert.throws(
		() => loadSubject(dir, { packages }),
		(err) =>
			err instanceof BridgeError && /own package entry/.test(err.message),
	);
});

test("archive entries outside package/, links and special files are refused", () => {
	const cases = {
		"parent segment": tgz(tarEntry("package/../evil.js", { body: "x" })),
		"parent via prefix": tgz(
			tarEntry("evil.js", { body: "x", prefix: "package/.." }),
		),
		"parent prefix": tgz(tarEntry("package/x.js", { body: "x", prefix: ".." })),
		"prefix outside package/": tgz(
			tarEntry("package/x.js", { body: "x", prefix: "other" }),
		),
		"dot segment": tgz(tarEntry("package/./x.js", { body: "x" })),
		"empty segment": tgz(tarEntry("package//x.js", { body: "x" })),
		"absolute path": tgz(tarEntry("/package/x.js", { body: "x" })),
		"outside package/": tgz(tarEntry("other/x.js", { body: "x" })),
		"bare top level": tgz(tarEntry("x.js", { body: "x" })),
		"file named package": tgz(tarEntry("package", { body: "x" })),
		"symlink out": tgz(
			tarEntry("package/link", { type: "2", linkname: "/etc/passwd" }),
		),
		"relative symlink": tgz(
			tarEntry("package/link", { type: "2", linkname: "../.." }),
		),
		"hard link": tgz(
			tarEntry("package/link", { type: "1", linkname: "package/x.js" }),
		),
		"character device": tgz(tarEntry("package/dev", { type: "3" })),
		fifo: tgz(tarEntry("package/fifo", { type: "6" })),
		"pax path escaping": tgz(
			paxEntry("path=package/../../evil.js"),
			tarEntry("package/fine.js", { body: "x" }),
		),
		"pax path outside": tgz(
			paxEntry("path=/tmp/evil.js"),
			tarEntry("package/fine.js", { body: "x" }),
		),
		"repeated file": tgz(
			tarEntry("package/x.js", { body: "a" }),
			tarEntry("package/x.js", { body: "b" }),
		),
		"path below a file": tgz(
			tarEntry("package/x.js", { body: "a" }),
			tarEntry("package/x.js/y.js", { body: "b" }),
		),
		"file over a directory": tgz(
			tarEntry("package/d/y.js", { body: "a" }),
			tarEntry("package/d", { body: "b" }),
		),
		"truncated body": zlib.gzipSync(
			tarEntry("package/x.js", { body: "abcdef" }).subarray(0, 515),
		),
		"malformed size": (() => {
			const e = tarEntry("package/x.js", { body: "a" });
			e.write("9", 124);
			return zlib.gzipSync(Buffer.concat([e, Buffer.alloc(1024)]));
		})(),
		"not gzip": Buffer.from("not an archive"),
	};
	const dir = fs.mkdtempSync(path.join(os.tmpdir(), "js-host-pkg-bad-"));
	try {
		for (const [label, archive] of Object.entries(cases)) {
			const file = path.join(dir, "a.tgz");
			fs.writeFileSync(file, archive);
			assert.throws(
				() => loadPackage(file, sha256(archive)),
				PackageError,
				label,
			);
		}
	} finally {
		fs.rmSync(dir, { recursive: true, force: true });
	}
});

test("an archive that expands past the size limit is refused", () => {
	const big = zlib.gzipSync(Buffer.alloc(MAX_UNPACKED_BYTES + 1024));
	assert.throws(() => readEntries(big), /within the size limit/);
});

test("extraction writes a read-only tree, exclusively, inside its directory", (t) => {
	const root = tempDir(t, "js-host-pkg-x-");
	const file = path.join(root, "a.tgz");
	const archive = goodArchive();
	fs.writeFileSync(file, archive);
	const { entries } = loadPackage(file, sha256(archive));
	const dest = path.join(root, "out");
	writePackage(entries, dest);
	for (const d of [dest, path.join(dest, "dist")]) {
		assert.equal(fs.statSync(d).mode & 0o777, 0o555, d);
	}
	for (const f of ["package.json", "dist/lib.js"]) {
		const full = path.join(dest, f);
		assert.equal(fs.lstatSync(full).isFile(), true, f);
		assert.equal(fs.statSync(full).mode & 0o777, 0o444, f);
	}
	assert.deepEqual(fs.readdirSync(dest).sort(), ["dist", "package.json"]);
	// A long path split into the ustar prefix and name lands where the joined
	// path says.
	const split = tgz(
		tarEntry("deep.js", { body: "d", prefix: "package/dist/a" }),
	);
	const splitFile = path.join(root, "split.tgz");
	fs.writeFileSync(splitFile, split);
	const splitDest = path.join(root, "split");
	writePackage(loadPackage(splitFile, sha256(split)).entries, splitDest);
	assert.equal(
		fs.readFileSync(path.join(splitDest, "dist/a/deep.js"), "utf8"),
		"d",
	);
	assert.equal(
		fs.readFileSync(path.join(dest, "dist/lib.js"), "utf8"),
		LIB_SOURCE,
	);
	// The destination must not exist yet: an existing directory (or a link
	// planted in its place) is never written through.
	const planted = path.join(root, "planted");
	fs.symlinkSync(os.tmpdir(), planted);
	assert.throws(() => writePackage(entries, planted), /EEXIST/);
});

test("the case directory's read-only package is removed after the case", (t) => {
	const { dir, packages } = packageSubject(t, goodArchive());
	// A private temporary directory, so other test files cannot interfere.
	const tmp = tempDir(t, "js-host-pkg-tmp-");
	const r = drive(
		["--subject", dir, "--env", "node", "--packages", packages],
		request("1"),
		{ ...process.env, TMPDIR: tmp },
	);
	assert.equal(r.code, 0, r.stderr);
	assert.equal(JSON.parse(r.stdout).status, "ok");
	assert.deepEqual(fs.readdirSync(tmp), []);
});

// The bundled package adapters, with their real archives.

const CANONPRIMS_CASES = [
	{
		input: '{"b":1,"a":[1e2,"x"]}',
		profile: "canonprims-jcs",
		status: "ok",
		value: '{"a":[100,"x"],"b":1}',
	},
	{
		input: '{"a":1,"a":2}',
		profile: "canonprims-jcs",
		status: "error",
		code: "duplicate_member",
		phase: "structure",
	},
	{
		input: "[[1]]",
		profile: "canonprims-jcs-depth1",
		status: "refused_bounded",
		code: "too_deep",
		phase: "limit",
	},
	{
		input: "[1,2]",
		profile: "canonprims-jcs-bytes2",
		status: "refused_bounded",
		code: "too_large",
		phase: "limit",
	},
	{
		input: "[1,",
		profile: "canonprims-jcs",
		status: "error",
		code: "invalid_json",
		phase: "syntax",
	},
];

test("canonprims-ts loads from its archive and answers", {
	skip: NO_SUBJECTS,
}, () => {
	const base = [
		"--subject",
		"canonprims-ts",
		"--env",
		"node",
		"--packages",
		SUBJECTS,
	];
	const hs = drive([...base, "--docpresser-handshake"]);
	assert.equal(hs.code, 0, hs.stderr);
	const facts = record(hs.stderr, "js-host-facts: ");
	assert.equal(facts.load.outcome, "loaded");
	assert.equal(JSON.parse(hs.stdout).subject_version, "0.1.5+pr26.6e08850");
	for (const c of CANONPRIMS_CASES) {
		const r = drive(base, request(c.input, { profile: c.profile }));
		assert.equal(r.code, 0, r.stderr);
		const response = JSON.parse(r.stdout);
		assert.equal(response.status, c.status, c.input);
		if (c.value !== undefined) {
			assert.equal(response.canonical_value, c.value);
		} else {
			assert.equal(response.error_code, c.code, c.input);
			assert.equal(response.error_phase, c.phase, c.input);
		}
	}
});

const YAML_CASES = [
	{ input: "b: 1\na: [1.0, x]\n", status: "ok", value: '{"b":1,"a":[1,"x"]}' },
	{
		input: "a: 1\na: 2\n",
		status: "error",
		code: "duplicate_key",
		phase: "structure",
	},
	{ input: "a: [\n", status: "error", code: "syntax", phase: "syntax" },
	{
		input: "x: &a {k: 1}\ny:\n  <<: *a\n",
		profile: "yamlprims-core-merge-apply",
		status: "ok",
		value: '{"x":{"k":1},"y":{"k":1}}',
	},
	{
		input: "# only a comment\n",
		status: "error",
		code: "type",
		phase: "structure",
	},
	{
		input: "? [a, b]\n: 1\n",
		status: "error",
		code: "type",
		phase: "resolution",
	},
	// The I-JSON projection's three type details, and the refusals that take
	// precedence over them.
	{ input: "a: \ufdd0\n", status: "error", code: "type", phase: "resolution" },
	{ input: "\ufdd0: 1\n", status: "error", code: "type", phase: "resolution" },
	{
		input: 'a: "\\ufffe"\n',
		status: "error",
		code: "type",
		phase: "resolution",
	},
	{
		input: "!foo [a]: 1\n",
		status: "error",
		code: "unknown_tag",
		phase: "resolution",
	},
	{
		input: "--- 1\n--- 2\n",
		status: "error",
		code: "multiple_documents",
		phase: "structure",
	},
	{
		input: "x: 1\n",
		profile: "yaml-core",
		status: "unsupported",
		code: "unsupported_profile",
	},
	{
		input: "a: [[[[[[[[[1]]]]]]]]]\n",
		profile: "yamlprims-core-limits",
		status: "refused_bounded",
		code: "limit_exceeded",
		phase: "limit",
	},
	{
		// Over max_input_bytes: reported in the input phase, as the native
		// driver does.
		input: `k: ${"x".repeat(70000)}\n`,
		profile: "yamlprims-core-limits",
		status: "error",
		code: "limit_exceeded",
		phase: "input",
	},
	// load_value: the native driver's answer, compact JSON with sorted keys
	// and Go's string escapes.
	{
		operation: "load_value",
		input: "",
		status: "ok",
		value: '[{"t":"null"}]',
		documents: 1,
	},
	{
		operation: "load_value",
		input: "",
		profile: "yamlprims-core-stream",
		status: "ok",
		value: "[]",
		documents: undefined,
	},
	{
		operation: "load_value",
		input: "--- 1\n--- 2\n",
		profile: "yaml-core",
		status: "ok",
		value: '[{"t":"int","v":"1"},{"t":"int","v":"2"}]',
		documents: 2,
	},
	{
		operation: "load_value",
		input: "--- 1\n--- 2\n",
		profile: "yamlprims-core",
		status: "error",
		code: "multiple_documents",
		phase: "structure",
	},
	{
		operation: "load_value",
		input:
			's: "\\u2028\\x07\\t\u00e9<"\nf: -0.0\nn: .nan\ni: 18446744073709551616\nb: false\nz: ~\nq: [1]\nt: !foo x\n',
		status: "ok",
		value:
			'[{"entries":[' +
			'[{"t":"str","v":"s"},{"t":"str","v":"\\u2028\\u0007\\t\u00e9<"}],' +
			'[{"t":"str","v":"f"},{"bits":"8000000000000000","t":"float"}],' +
			'[{"t":"str","v":"n"},{"bits":"7ff8000000000000","t":"float"}],' +
			'[{"t":"str","v":"i"},{"t":"int","v":"18446744073709551616"}],' +
			'[{"t":"str","v":"b"},{"t":"bool","v":false}],' +
			'[{"t":"str","v":"z"},{"t":"null"}],' +
			'[{"t":"str","v":"q"},{"items":[{"t":"int","v":"1"}],"t":"seq"}],' +
			'[{"t":"str","v":"t"},{"inner":{"t":"str","v":"x"},"t":"tagged","tag":"!foo"}]' +
			'],"t":"map"}]',
		documents: 1,
	},
	{
		operation: "load_value",
		input: "<<: {a: 1}\n",
		profile: "yaml-core",
		status: "ok",
		value:
			'[{"entries":[[{"t":"str","v":"<<"},{"entries":[[{"t":"str","v":"a"},{"t":"int","v":"1"}]],"t":"map"}]],"t":"map"}]',
		documents: 1,
	},
	{
		operation: "load_value",
		input: "<<: {a: 1}\n",
		status: "error",
		code: "merge_rejected",
		phase: "structure",
	},
];

test("yamlprims-ts loads from its archive and answers", {
	skip: NO_SUBJECTS,
}, () => {
	const base = [
		"--subject",
		"yamlprims-ts",
		"--env",
		"node",
		"--packages",
		SUBJECTS,
	];
	const hs = drive([...base, "--docpresser-handshake"]);
	assert.equal(hs.code, 0, hs.stderr);
	assert.equal(record(hs.stderr, "js-host-facts: ").load.outcome, "loaded");
	for (const c of YAML_CASES) {
		const r = drive(
			base,
			request(c.input, {
				format: "yaml",
				operation: c.operation ?? "project_ijson",
				...(c.profile ? { profile: c.profile } : {}),
			}),
		);
		assert.equal(r.code, 0, r.stderr);
		const response = JSON.parse(r.stdout);
		assert.equal(response.status, c.status, c.input);
		if (c.value !== undefined) {
			assert.equal(response.canonical_value, c.value);
			if ("documents" in c) {
				assert.equal(response.document_count, c.documents, c.input);
			}
		} else {
			assert.equal(response.error_code, c.code, c.input);
			if (c.phase) {
				assert.equal(response.error_phase, c.phase, c.input);
			}
		}
	}
});

test("yamlprims-ts compiles WebAssembly at load: strict CSP refuses it by policy", {
	skip:
		NO_SUBJECTS ||
		(!BROWSER &&
			"JS_HOST_TEST_BROWSER not set: the pinned chrome-headless-shell"),
}, () => {
	const r = drive([
		"--subject",
		"yamlprims-ts",
		"--env",
		"browser-strict-csp",
		"--browser",
		BROWSER,
		"--packages",
		SUBJECTS,
		"--docpresser-handshake",
	]);
	assert.equal(r.code, 0, r.stderr);
	const load = record(r.stderr, "js-host-facts: ").load;
	assert.equal(load.outcome, "refused_by_policy");
	assert.equal(load.directive, "script-src");
	assert.equal(load.error_class, "CompileError");
});

test("yamlprims-ts on the edge isolate: the load fails at WebAssembly compilation", {
	skip:
		NO_SUBJECTS ||
		(!WORKERD && "JS_HOST_TEST_WORKERD not set: the pinned workerd"),
}, () => {
	const r = drive([
		"--subject",
		"yamlprims-ts",
		"--env",
		"edge-isolate",
		"--workerd",
		WORKERD,
		"--packages",
		SUBJECTS,
		"--docpresser-handshake",
	]);
	assert.equal(r.code, 0, r.stderr);
	const load = record(r.stderr, "js-host-facts: ").load;
	assert.equal(load.outcome, "failed");
	assert.equal(load.error_class, "CompileError");
});

test("canonprims-ts loads under the strict browser policy and the edge isolate", {
	skip:
		NO_SUBJECTS ||
		((!BROWSER || !WORKERD) &&
			"JS_HOST_TEST_BROWSER and JS_HOST_TEST_WORKERD not both set"),
}, () => {
	for (const env of ["browser-strict-csp", "edge-isolate"]) {
		const r = drive([
			"--subject",
			"canonprims-ts",
			"--env",
			env,
			"--browser",
			BROWSER,
			"--workerd",
			WORKERD,
			"--packages",
			SUBJECTS,
			"--docpresser-handshake",
		]);
		assert.equal(r.code, 0, r.stderr);
		assert.equal(
			record(r.stderr, "js-host-facts: ").load.outcome,
			"loaded",
			env,
		);
	}
});
