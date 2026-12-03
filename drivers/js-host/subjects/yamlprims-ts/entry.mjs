// yamlprims-ts: the yamlprims TypeScript package from npm, run as a js-host
// subject. The package compiles its WebAssembly module when it is imported,
// so an environment that refuses WebAssembly compilation refuses the load.
//
// The package is not bundled here: subject.json names its archive and digest,
// and the bridge extracts it to ./package for each case. Operations:
//
// - load_value: load (one document) or loadAll (a document stream, for the
//   stream profiles), answered as the native yamlprims driver answers: a JSON
//   array of the documents in the docpresser value notation, with object
//   keys sorted and strings escaped as Go's encoding/json writes them.
// - project_ijson: loadIjson, which returns I-JSON text with RFC 8785 number
//   and string forms, in source member order (not the RFC 8785 member sort).
//
// Error kinds pass through as codes, except:
// - limit_exceeded on max_input_bytes is its own code (input phase, as the
//   native driver reports it);
// - a type error carries what the I-JSON projection could not take: an input
//   with no document (structure), a non-string mapping key or a
//   noncharacter (value). Any other type detail is answered with the generic
//   code "type" (value phase).
import {
	load,
	loadAll,
	loadIjson,
	YamlprimsError,
} from "./package/dist/index.js";

const ID = "yamlprims-ts";
const VERSION = "0.3.1";

// The native yamlprims driver's limits for yamlprims-core-limits.
const CORE_LIMITS = {
	maxInputBytes: 65536,
	maxDepth: 8,
	maxNodes: 64,
	maxExpandedNodes: 32,
	maxAliasEvents: 8,
	maxOwnedBytes: 8192,
	maxScalarBytes: 1024,
	maxKeyBytes: 512,
	maxMappingEntries: 16,
	maxDocuments: 4,
	maxOutputBytes: 65536,
	maxWarnings: 16,
};

// Request profile -> loader options and whether load_value reads a document
// stream, as the native driver maps them. "" (no profile) and
// yamlprims-core use the package defaults (merge keys rejected).
const VALUE_PROFILES = {
	"": { options: {}, stream: false },
	"yamlprims-core": { options: {}, stream: false },
	"yaml-core": { options: { mergeKeys: "as_key" }, stream: true },
	"yamlprims-core-stream": { options: { mergeKeys: "reject" }, stream: true },
	"yamlprims-core-merge-apply": {
		options: { mergeKeys: "apply" },
		stream: false,
	},
	"yamlprims-core-merge-as-key": {
		options: { mergeKeys: "as_key" },
		stream: false,
	},
	"yamlprims-core-limits": { options: { limits: CORE_LIMITS }, stream: false },
};

// I-JSON profiles: the I-JSON projection refuses keeping "<<" as a key, so
// the profiles that do are not offered.
const IJSON_PROFILES = {
	"": {},
	"yamlprims-core": {},
	"yamlprims-core-merge-apply": { mergeKeys: "apply" },
	"yamlprims-core-limits": { limits: CORE_LIMITS },
};

const TYPE_DETAILS = new Set([
	"empty_stream",
	"non_string_key",
	"noncharacter",
]);

export function describe() {
	return { id: ID, version: VERSION };
}

function refusal(err) {
	if (!(err instanceof YamlprimsError)) {
		throw err;
	}
	const limit =
		err.kind === "limit_exceeded" && typeof err.detail?.limit === "string"
			? err.detail.limit
			: null;
	if (limit === "max_input_bytes") {
		return { ok: false, code: "limit_exceeded.max_input_bytes", limit };
	}
	if (err.kind === "type") {
		const found = err.detail?.found;
		return {
			ok: false,
			code: TYPE_DETAILS.has(found) ? `type.${found}` : "type",
		};
	}
	return limit === null
		? { ok: false, code: err.kind }
		: { ok: false, code: err.kind, limit };
}

function selected(table, options) {
	const profile = options?.profile ?? "";
	if (!Object.hasOwn(table, profile)) {
		// The bridge admits only the profiles subject.json lists.
		throw new Error("profile not supported by the adapter");
	}
	return table[profile];
}

const HEX = "0123456789abcdef";

// goString writes s as Go's encoding/json does with HTML escaping off.
function goString(s) {
	let out = '"';
	for (const ch of s) {
		const c = ch.codePointAt(0);
		if (ch === '"') out += '\\"';
		else if (ch === "\\") out += "\\\\";
		else if (ch === "\n") out += "\\n";
		else if (ch === "\r") out += "\\r";
		else if (ch === "\t") out += "\\t";
		else if (ch === "\b") out += "\\b";
		else if (ch === "\f") out += "\\f";
		else if (c < 0x20) out += `\\u00${HEX[c >> 4]}${HEX[c & 15]}`;
		else if (c === 0x2028) out += "\\u2028";
		else if (c === 0x2029) out += "\\u2029";
		else out += ch;
	}
	return `${out}"`;
}

// notation writes a node in the docpresser value notation, keys sorted.
function notation(node) {
	switch (node.kind) {
		case "null":
			return '{"t":"null"}';
		case "bool":
			return `{"t":"bool","v":${node.value ? "true" : "false"}}`;
		case "int":
			return `{"t":"int","v":${goString(String(node.value))}}`;
		case "float": {
			const bits = Number.isNaN(node.value) ? "7ff8000000000000" : node.bits;
			return `{"bits":${goString(bits)},"t":"float"}`;
		}
		case "string":
			return `{"t":"str","v":${goString(node.value)}}`;
		case "sequence":
			return `{"items":[${node.items.map(notation).join(",")}],"t":"seq"}`;
		case "mapping":
			return `{"entries":[${node.entries
				.map(([k, v]) => `[${notation(k)},${notation(v)}]`)
				.join(",")}],"t":"map"}`;
		case "tagged":
			return `{"inner":${notation(node.value)},"t":"tagged","tag":${goString(node.tag.uri)}}`;
		default:
			throw new Error("unknown yamlprims node kind");
	}
}

const encoder = new TextEncoder();

export function loadValue(input, options) {
	const { options: loaderOptions, stream } = selected(VALUE_PROFILES, options);
	let docs;
	try {
		docs = stream
			? loadAll(input, loaderOptions)
			: [load(input, loaderOptions)];
	} catch (err) {
		return refusal(err);
	}
	return {
		ok: true,
		bytes: encoder.encode(`[${docs.map((d) => notation(d.root)).join(",")}]`),
		documents: docs.length,
	};
}

export function projectIjson(input, options) {
	let text;
	try {
		text = loadIjson(input, selected(IJSON_PROFILES, options));
	} catch (err) {
		return refusal(err);
	}
	return { ok: true, bytes: encoder.encode(text) };
}
