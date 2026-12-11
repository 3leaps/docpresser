package contract

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// DraftURL is the only JSON Schema dialect contract assets may declare.
const DraftURL = "https://json-schema.org/draft/2020-12/schema"

// Contract assets use a closed subset of JSON Schema 2020-12: the keywords
// below, $id only as each file's root identity, and $ref only to a location
// in the same contract that this check validated as a schema. Dynamic and
// recursive references, anchors, vocabularies, content keywords (compiled
// but not asserted), format (an annotation unless a validator opts in) and
// unknown keywords are refused; a string shape that must hold is written as a
// pattern. Keyword semantics decide where a subschema can appear, so data
// inside const, enum, default and examples is never read as a schema.
var (
	schemaMapKeywords = map[string]bool{
		"properties": true, "patternProperties": true, "$defs": true, "dependentSchemas": true,
	}
	schemaKeywords = map[string]bool{
		"items": true, "additionalProperties": true, "not": true, "if": true, "then": true,
		"else": true, "contains": true, "propertyNames": true, "unevaluatedItems": true,
		"unevaluatedProperties": true,
	}
	schemaArrayKeywords = map[string]bool{
		"allOf": true, "anyOf": true, "oneOf": true, "prefixItems": true,
	}
	valueKeywords = map[string]bool{
		"$ref": true, "$comment": true, "type": true, "enum": true, "const": true,
		"multipleOf": true, "maximum": true, "exclusiveMaximum": true, "minimum": true,
		"exclusiveMinimum": true, "maxLength": true, "minLength": true, "pattern": true,
		"maxItems": true, "minItems": true, "uniqueItems": true, "maxContains": true,
		"minContains": true, "maxProperties": true, "minProperties": true, "required": true,
		"dependentRequired": true, "title": true, "description": true,
		"default": true, "deprecated": true, "readOnly": true, "writeOnly": true,
		"examples": true,
	}
)

// assetPolicy is what the policy check learned about one asset.
type assetPolicy struct {
	// checked holds the JSON pointer of every location validated as a schema
	// ("" is the root).
	checked map[string]bool
	// refs maps the pointer of each $ref member to its value.
	refs map[string]string
}

// checkAssetPolicy checks one asset against the closed subset, or returns an
// error naming the first violation. wantID is the asset's required $id.
func checkAssetPolicy(name string, data []byte, wantID string) (*assetPolicy, error) {
	root, err := strictObject(data)
	if err != nil {
		return nil, refuse(CodeMalformed, "asset %s: %v", name, err)
	}
	for key := range root {
		lower := strings.ToLower(key)
		if (lower == "$id" && key != "$id") || (lower == "$schema" && key != "$schema") {
			return nil, refuse(CodeMalformed, "asset %s: header key %q differs in case from the JSON Schema keyword", name, key)
		}
	}
	var gotID, gotSchema string
	if raw, ok := root["$id"]; !ok || json.Unmarshal(raw, &gotID) != nil || gotID != wantID {
		return nil, refuse(CodeMalformed, "asset %s: $id must be %q", name, wantID)
	}
	if raw, ok := root["$schema"]; !ok || json.Unmarshal(raw, &gotSchema) != nil || gotSchema != DraftURL {
		return nil, refuse(CodeMalformed, "asset %s: $schema must be %q", name, DraftURL)
	}
	ap := &assetPolicy{checked: map[string]bool{"": true}, refs: map[string]string{}}
	if err := checkSchema(name, "", root, true, ap); err != nil {
		return nil, err
	}
	return ap, nil
}

// pointerToken escapes one JSON pointer reference token (RFC 6901).
func pointerToken(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

func checkSchema(name, pointer string, members map[string]json.RawMessage, isRoot bool, ap *assetPolicy) error {
	for key, raw := range members {
		at := pointer + "/" + pointerToken(key)
		switch {
		case key == "$id" || key == "$schema":
			if !isRoot {
				return refuse(CodeMalformed, "asset %s: %s is only allowed at the file root", name, at)
			}
		case key == "$ref":
			var s string
			if json.Unmarshal(raw, &s) != nil {
				return refuse(CodeMalformed, "asset %s: %s is not a string", name, at)
			}
			ap.refs[at] = s
		case valueKeywords[key]:
			// data or annotation; never descended into
		case schemaKeywords[key]:
			if err := checkSubschema(name, at, raw, ap); err != nil {
				return err
			}
		case schemaMapKeywords[key]:
			m, err := strictObject(raw)
			if err != nil {
				return refuse(CodeMalformed, "asset %s: %s: %v", name, at, err)
			}
			for k, sub := range m {
				if err := checkSubschema(name, at+"/"+pointerToken(k), sub, ap); err != nil {
					return err
				}
			}
		case schemaArrayKeywords[key]:
			var arr []json.RawMessage
			if json.Unmarshal(raw, &arr) != nil {
				return refuse(CodeMalformed, "asset %s: %s is not an array", name, at)
			}
			for i, sub := range arr {
				if err := checkSubschema(name, at+"/"+strconv.Itoa(i), sub, ap); err != nil {
					return err
				}
			}
		default:
			return refuse(CodeMalformed, "asset %s: keyword %s is not allowed in contract schemas", name, at)
		}
	}
	return nil
}

func checkSubschema(name, at string, raw json.RawMessage, ap *assetPolicy) error {
	ap.checked[at] = true
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "true" || trimmed == "false" {
		return nil
	}
	m, err := strictObject(raw)
	if err != nil {
		return refuse(CodeMalformed, "asset %s: %s is not a schema: %v", name, at, err)
	}
	return checkSchema(name, at, m, false, ap)
}

// plainRef is the only $ref form contract assets may use: a relative path of
// safe characters and an optional fragment that is a JSON pointer of plain
// tokens. Without '%' or '~' there is nothing to decode, so the location this
// check approves is the location the compiler reads.
var plainRef = regexp.MustCompile(`^[a-z0-9._/-]*(#(/[A-Za-z0-9_.$-]+)*)?$`)

// checkRefs resolves every $ref in every asset against the asset's own $id
// (RFC 3986; nested $id and anchors are refused, so the file is the only base)
// and requires the target to be a location in this contract that the policy
// check validated as a schema. This covers references the compiler resolves
// and later discards, such as the root of an asset named only by a fragment.
func checkRefs(id ID, policies map[string]*assetPolicy, names map[string]string) error {
	for loc, ap := range policies {
		base, err := url.Parse(loc)
		if err != nil {
			return refuse(CodeMalformed, "contract %s asset %s: %v", id, names[loc], err)
		}
		for at, ref := range ap.refs {
			if !plainRef.MatchString(ref) {
				return refuse(CodeMalformed, "contract %s asset %s: $ref %q at %s is not a plain reference (relative path and pointer without escapes)", id, names[loc], ref, at)
			}
			u, err := url.Parse(ref)
			if err != nil {
				return refuse(CodeMalformed, "contract %s asset %s: $ref %q at %s: %v", id, names[loc], ref, at, err)
			}
			target := base.ResolveReference(u)
			pointer := target.Fragment
			target.Fragment, target.RawFragment = "", ""
			resource := target.String()
			tp, ok := policies[resource]
			if !ok {
				return refuse(CodeMalformed, "contract %s asset %s: $ref %q at %s is not one of the contract's assets", id, names[loc], ref, at)
			}
			if !tp.checked[pointer] {
				return refuse(CodeMalformed, "contract %s asset %s: $ref %q at %s does not target a location checked as a schema", id, names[loc], ref, at)
			}
		}
	}
	return nil
}
