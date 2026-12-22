package contract

import (
	"bytes"
	"encoding/json"
	"io"
)

// LegacyVersion is the version string of artifacts written before contract
// identities existed.
const LegacyVersion = "docpresser/v0"

// legacyVerifiers maps each released docpresser/v0 schema-inventory digest to
// the newest release that verifies it.
var legacyVerifiers = map[string]string{
	"30c90f7592b99f37f968e35eb6bf90bcd469d0fe59f38b5af4e93009a1229adc": "v0.1.0",
	"c70e007c695e3ed8414b66fef079c4edab52900d593e37877ccb328c04e1389d": "v0.2.5",
}

// LegacyVerifier returns the docpresser release that verifies artifacts with
// the given docpresser/v0 schema digest, if it is a released one.
func LegacyVerifier(schemaSHA256 string) (string, bool) {
	v, ok := legacyVerifiers[schemaSHA256]
	return v, ok
}

// Identify reads the contract identity recorded at the top level of a JSON
// artifact. It distinguishes a docpresser/v0 artifact (refused with the
// release that verifies it) from a new-shape artifact whose identity is
// missing, malformed or contradictory. The whole document must pass
// CheckStrict first, so no member is read differently later. It does not
// consult a registry.
func Identify(doc []byte) (Ref, error) {
	if err := CheckStrict(doc); err != nil {
		return Ref{}, err
	}
	top, err := strictObject(doc)
	if err != nil {
		return Ref{}, err
	}
	var version string
	if raw, ok := top["version"]; ok {
		_ = json.Unmarshal(raw, &version)
	}
	rawLegacy, hasLegacyDigest := top["schema_sha256"]
	rawContract, hasContract := top["contract"]

	if !hasContract {
		if version == LegacyVersion && hasLegacyDigest {
			var digest string
			if err := json.Unmarshal(rawLegacy, &digest); err != nil {
				return Ref{}, refuse(CodeLegacyV0, "docpresser/v0 artifact with a non-string schema_sha256; it predates contract identities")
			}
			if release, ok := LegacyVerifier(digest); ok {
				return Ref{}, refuse(CodeLegacyV0, "docpresser/v0 artifact (schema %s); verify it with docpresser %s", digest, release)
			}
			return Ref{}, refuse(CodeLegacyV0, "docpresser/v0 artifact with unreleased schema digest %s; no release verifies it", digest)
		}
		return Ref{}, refuse(CodeMissing, "artifact records no contract identity")
	}
	if hasLegacyDigest || version == LegacyVersion {
		return Ref{}, refuse(CodeContradictory, "artifact records a contract identity and docpresser/v0 fields")
	}
	members, err := strictObject(rawContract)
	if err != nil || len(members) != 2 {
		return Ref{}, refuse(CodeMalformed, "contract identity is not exactly {id, sha256}")
	}
	var ref Ref
	for key, dst := range map[string]*string{"id": &ref.ID, "sha256": &ref.SHA256} {
		raw, ok := members[key]
		if !ok || json.Unmarshal(raw, dst) != nil {
			return Ref{}, refuse(CodeMalformed, "contract identity %s is missing or not a string", key)
		}
	}
	if _, err := ref.Check(); err != nil {
		return Ref{}, err
	}
	return ref, nil
}

// strictObject decodes a single JSON object's members, refusing repeated
// keys and trailing data so a member cannot be shadowed.
func strictObject(doc []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, refuse(CodeMalformed, "artifact is not a JSON object")
	}
	top := map[string]json.RawMessage{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, refuse(CodeMalformed, "artifact is not a JSON object: %v", err)
		}
		key, _ := keyTok.(string)
		if _, dup := top[key]; dup {
			return nil, refuse(CodeMalformed, "artifact repeats the key %q", key)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, refuse(CodeMalformed, "artifact member %q: %v", key, err)
		}
		top[key] = raw
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, refuse(CodeMalformed, "artifact is not a JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, refuse(CodeMalformed, "artifact has data after the JSON object")
	}
	return top, nil
}
