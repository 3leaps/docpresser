// yamlprims-ts: the yamlprims TypeScript package from npm, run as a js-host
// subject. The package compiles its WebAssembly module when it is imported,
// so an environment that refuses WebAssembly compilation refuses the load.
//
// The package is not bundled here: subject.json names its archive and digest,
// and the bridge extracts it to ./package for each case. The operation is
// project_ijson: loadIjson returns I-JSON text with RFC 8785 number and
// string forms, in source member order (not the RFC 8785 member sort).
//
// Error kinds pass through as codes. A limit_exceeded error carries the
// limit it hit; one on max_input_bytes is a separate code, reported in the
// input phase as the native yamlprims driver does. A type error for an empty
// stream (no document to project) or a non-string mapping key gets its own
// code; other type errors are unmapped.
import { loadIjson, YamlprimsError } from "./package/dist/index.js";

const ID = "yamlprims-ts";
const VERSION = "0.3.1";

// Request profile -> loader options. "" (no profile) uses the package's
// I-JSON defaults (merge keys rejected). Profiles that keep "<<" as a key
// are not offered: the I-JSON projection refuses that option.
const PROFILES = {
	"": {},
	"yamlprims-core-merge-apply": { mergeKeys: "apply" },
	// The native yamlprims driver's limits for this profile.
	"yamlprims-core-limits": {
		limits: {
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
		},
	},
};

export function describe() {
	return { id: ID, version: VERSION };
}

const encoder = new TextEncoder();

export function projectIjson(input, options) {
	const profile = options?.profile ?? "";
	if (!Object.hasOwn(PROFILES, profile)) {
		// The bridge admits only the profiles subject.json lists.
		throw new Error("profile not supported by the adapter");
	}
	let text;
	try {
		text = loadIjson(input, PROFILES[profile]);
	} catch (err) {
		if (err instanceof YamlprimsError) {
			const limit =
				err.kind === "limit_exceeded" && typeof err.detail?.limit === "string"
					? err.detail.limit
					: null;
			if (limit === "max_input_bytes") {
				return { ok: false, code: "limit_exceeded.max_input_bytes", limit };
			}
			// A type error says what the I-JSON projection could not take: an
			// input with no document, or a mapping key that is not a string.
			// Any other type error is left unmapped.
			const found = err.kind === "type" ? err.detail?.found : undefined;
			if (found === "empty_stream" || found === "non_string_key") {
				return { ok: false, code: `type.${found}` };
			}
			return limit === null
				? { ok: false, code: err.kind }
				: { ok: false, code: err.kind, limit };
		}
		throw err;
	}
	return { ok: true, bytes: encoder.encode(text) };
}
