// Subject packages: a gzipped tar archive (as npm pack writes) named in
// subject.json by file name and SHA-256. The archive is read with this
// module's own minimal tar reader, so what it may create is decided here:
// only regular files and directories under the archive's top-level
// "package/" directory, at plain relative paths. Anything else (an absolute
// path, a ".." segment, a link, a device, an entry outside "package/") makes
// the whole archive unusable. The written tree is read-only.
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";

export class PackageError extends Error {
	constructor(message, detail = {}) {
		super(message);
		this.name = "PackageError";
		this.detail = detail;
	}
}

const BLOCK = 512;
// The most an archive may expand to.
export const MAX_UNPACKED_BYTES = 64 * 1024 * 1024;

function field(header, offset, length) {
	const raw = header.subarray(offset, offset + length);
	const end = raw.indexOf(0);
	return raw.subarray(0, end === -1 ? length : end).toString("utf8");
}

function octal(header, offset, length) {
	const text = field(header, offset, length).trim();
	if (!/^[0-7]*$/.test(text)) {
		throw new PackageError("the package archive has a malformed entry header");
	}
	return text === "" ? 0 : Number.parseInt(text, 8);
}

// paxPath returns the "path" record of a pax extended header, if any.
function paxPath(body) {
	let rest = body.toString("utf8");
	while (rest.length > 0) {
		const space = rest.indexOf(" ");
		const length = Number.parseInt(rest.slice(0, space), 10);
		if (!(length > 0)) {
			throw new PackageError("the package archive has a malformed pax header");
		}
		const record = rest.slice(space + 1, length - 1);
		rest = rest.slice(length);
		if (record.startsWith("path=")) {
			return record.slice(5);
		}
	}
	return null;
}

// relativeName maps an archive path to its path below "package/", or throws.
function relativeName(name) {
	const trimmed = name.replace(/\/+$/, "");
	const segments = trimmed.split("/");
	if (
		trimmed.startsWith("/") ||
		segments[0] !== "package" ||
		segments.some((s) => s === "" || s === "." || s === "..")
	) {
		throw new PackageError(
			"the package archive has an entry outside package/",
			{
				entry: name,
			},
		);
	}
	return segments.slice(1).join("/");
}

// readEntries lists the archive's entries as { name, type, data }, where
// name is the path below "package/" and type is "file" or "directory".
export function readEntries(archiveBytes) {
	let tar;
	try {
		tar = zlib.gunzipSync(archiveBytes, {
			maxOutputLength: MAX_UNPACKED_BYTES,
		});
	} catch (err) {
		throw new PackageError(
			"the package archive is not gzip data within the size limit",
			{
				error: err.message,
			},
		);
	}
	const entries = [];
	let offset = 0;
	let pendingPath = null;
	while (offset + BLOCK <= tar.length) {
		const header = tar.subarray(offset, offset + BLOCK);
		if (header.every((b) => b === 0)) {
			break;
		}
		const size = octal(header, 124, 12);
		const type = String.fromCharCode(header[156] || 0x30);
		const prefix = field(header, 345, 155);
		const base = field(header, 0, 100);
		const name = pendingPath ?? (prefix ? `${prefix}/${base}` : base);
		const bodyStart = offset + BLOCK;
		const body = tar.subarray(bodyStart, bodyStart + size);
		if (body.length !== size) {
			throw new PackageError("the package archive is truncated");
		}
		offset = bodyStart + Math.ceil(size / BLOCK) * BLOCK;
		if (type === "x") {
			pendingPath = paxPath(body);
			continue;
		}
		if (type === "g") {
			continue;
		}
		pendingPath = null;
		if (type === "0" || type === "\0") {
			const rel = relativeName(name);
			if (rel === "") {
				throw new PackageError("the package archive has a file named package/");
			}
			entries.push({ name: rel, type: "file", data: Buffer.from(body) });
		} else if (type === "5") {
			const rel = relativeName(name);
			entries.push({ name: rel, type: "directory", data: null });
		} else {
			throw new PackageError(
				"the package archive has an entry that is not a file or directory",
				{ entry: name, type },
			);
		}
	}
	return entries;
}

// loadPackage reads the archive at archivePath, checks it against its
// expected SHA-256 and lists its entries. It refuses an archive whose entries
// collide: a repeated path, or a path below a file.
export function loadPackage(archivePath, expectedSha256) {
	let bytes;
	try {
		bytes = fs.readFileSync(archivePath);
	} catch (err) {
		throw new PackageError("cannot read the package archive", {
			path: archivePath,
			error: err.message,
		});
	}
	const actual = crypto.createHash("sha256").update(bytes).digest("hex");
	if (actual !== expectedSha256) {
		throw new PackageError("the package archive does not match its digest", {
			expected: expectedSha256,
			actual,
		});
	}
	const entries = readEntries(bytes);
	const files = new Set();
	const dirs = new Set([""]);
	for (const entry of entries) {
		const segments = entry.name.split("/");
		for (let i = 1; i < segments.length; i++) {
			const parent = segments.slice(0, i).join("/");
			if (files.has(parent)) {
				throw new PackageError("the package archive has a path below a file", {
					entry: entry.name,
				});
			}
			dirs.add(parent);
		}
		if (entry.type === "file") {
			if (files.has(entry.name) || dirs.has(entry.name)) {
				throw new PackageError("the package archive repeats a path", {
					entry: entry.name,
				});
			}
			files.add(entry.name);
		} else if (files.has(entry.name)) {
			throw new PackageError("the package archive repeats a path", {
				entry: entry.name,
			});
		} else {
			dirs.add(entry.name);
		}
	}
	return { sha256: actual, entries, fileCount: files.size };
}

// writePackage writes entries (from loadPackage) below dest, which must not
// exist yet. Files are created exclusively (an existing path is never
// followed or replaced) and made read-only, then every directory is made
// read-only, deepest first.
export function writePackage(entries, dest) {
	fs.mkdirSync(dest);
	const root = fs.realpathSync(dest);
	const dirs = new Set([root]);
	for (const entry of entries) {
		const target = path.join(root, ...entry.name.split("/"));
		if (target !== root && !target.startsWith(`${root}${path.sep}`)) {
			throw new PackageError("the package archive escapes its directory", {
				entry: entry.name,
			});
		}
		const dir = entry.type === "directory" ? target : path.dirname(target);
		fs.mkdirSync(dir, { recursive: true });
		for (let d = dir; d.startsWith(root); d = path.dirname(d)) {
			dirs.add(d);
			if (d === root) {
				break;
			}
		}
		if (entry.type === "file") {
			fs.writeFileSync(target, entry.data, { flag: "wx", mode: 0o444 });
			fs.chmodSync(target, 0o444);
		}
	}
	for (const dir of [...dirs].sort((a, b) => b.length - a.length)) {
		fs.chmodSync(dir, 0o555);
	}
}

// makeTreeWritable gives the owner write access to every directory below
// (and including) dir, without following symbolic links, so the tree can be
// removed.
export function makeTreeWritable(dir) {
	let stat;
	try {
		stat = fs.lstatSync(dir);
	} catch {
		return;
	}
	if (!stat.isDirectory()) {
		return;
	}
	try {
		fs.chmodSync(dir, 0o700);
	} catch {
		return;
	}
	for (const name of fs.readdirSync(dir)) {
		makeTreeWritable(path.join(dir, name));
	}
}
