// canonprims-ts: the canonprims TypeScript package built without WebAssembly
// (pure TypeScript), run as a js-host subject.
//
// The package is not bundled here: subject.json names its archive and digest,
// and the bridge extracts it to ./package for each case. This adapter only
// maps the request profile to canonprims limits and the result to the js-host
// subject contract. Refusal codes pass through unchanged.
import {
	canonicalize,
	limits,
	Refusal,
	VERSION as PACKAGE_VERSION,
} from "./package/dist/index.js";

const ID = "canonprims-ts";
// The source the archive was built from: the head of canonprims pull request
// 26 (6e08850), before release.
const BUILD = "pr26.6e08850";

// Request profile -> limit overrides. "" (no profile) and canonprims-jcs use
// the canonprims defaults; the others override one limit each.
const PROFILES = {
	"": {},
	"canonprims-jcs": {},
	"canonprims-jcs-bytes2": { maxBytes: 2 },
	"canonprims-jcs-bytes4": { maxBytes: 4 },
	"canonprims-jcs-depth0": { maxDepth: 0 },
	"canonprims-jcs-depth1": { maxDepth: 1 },
	"canonprims-jcs-members0": { maxObjectMembers: 0 },
	"canonprims-jcs-members2": { maxObjectMembers: 2 },
	"canonprims-jcs-string3": { maxStringBytes: 3 },
};

// The limit a code names, where only one limit can give it. too_large comes
// from several limits, so it names none.
const LIMIT_OF_CODE = { too_deep: "max_depth" };

export function describe() {
	return { id: ID, version: `${PACKAGE_VERSION}+${BUILD}` };
}

export function projectJcs(input, options) {
	const profile = options?.profile ?? "";
	if (!Object.hasOwn(PROFILES, profile)) {
		// The bridge admits only the profiles subject.json lists.
		throw new Error("profile not supported by the adapter");
	}
	try {
		return { ok: true, bytes: canonicalize(input, limits(PROFILES[profile])) };
	} catch (err) {
		if (err instanceof Refusal) {
			const limit = LIMIT_OF_CODE[err.code];
			return limit === undefined
				? { ok: false, code: err.code }
				: { ok: false, code: err.code, limit };
		}
		throw err;
	}
}
