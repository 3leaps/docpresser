package contract

import (
	"encoding/json"
	"strconv"
	"strings"
)

// DraftURL is the only JSON Schema dialect contract assets may declare.
const DraftURL = "https://json-schema.org/draft/2020-12/schema"

// Contract assets use a closed subset of JSON Schema 2020-12: the keywords
// below, $id only as each file's root identity, and $ref only to other
// assets of the same contract (checked on the compiled schema). Dynamic and
// recursive references, anchors, vocabularies and unknown keywords are
// refused. Keyword semantics decide where a subschema can appear, so data
// inside const, enum, default and examples is never read as a schema.
var (
	schemaMapKeywords = map[string]bool{
		"properties": true, "patternProperties": true, "$defs": true, "dependentSchemas": true,
	}
	schemaKeywords = map[string]bool{
		"items": true, "additionalProperties": true, "not": true, "if": true, "then": true,
		"else": true, "contains": true, "propertyNames": true, "unevaluatedItems": true,
		"unevaluatedProperties": true, "contentSchema": true,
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
		"dependentRequired": true, "format": true, "title": true, "description": true,
		"default": true, "deprecated": true, "readOnly": true, "writeOnly": true,
		"examples": true, "contentEncoding": true, "contentMediaType": true,
	}
)

// checkAssetPolicy checks one asset against the closed subset and returns
// the JSON pointers of every location it checked as a schema ("" is the
// root), or an error naming the first violation. wantID is the asset's
// required $id. The compiled schema may only use locations in that set.
func checkAssetPolicy(name string, data []byte, wantID string) (map[string]bool, error) {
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
	checked := map[string]bool{"": true}
	if err := checkSchema(name, "", root, true, checked); err != nil {
		return nil, err
	}
	return checked, nil
}

// pointerToken escapes one JSON pointer reference token (RFC 6901).
func pointerToken(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

func checkSchema(name, pointer string, members map[string]json.RawMessage, isRoot bool, checked map[string]bool) error {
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
		case valueKeywords[key]:
			// data or annotation; never descended into
		case schemaKeywords[key]:
			if err := checkSubschema(name, at, raw, checked); err != nil {
				return err
			}
		case schemaMapKeywords[key]:
			m, err := strictObject(raw)
			if err != nil {
				return refuse(CodeMalformed, "asset %s: %s: %v", name, at, err)
			}
			for k, sub := range m {
				if err := checkSubschema(name, at+"/"+pointerToken(k), sub, checked); err != nil {
					return err
				}
			}
		case schemaArrayKeywords[key]:
			var arr []json.RawMessage
			if json.Unmarshal(raw, &arr) != nil {
				return refuse(CodeMalformed, "asset %s: %s is not an array", name, at)
			}
			for i, sub := range arr {
				if err := checkSubschema(name, at+"/"+strconv.Itoa(i), sub, checked); err != nil {
					return err
				}
			}
		default:
			return refuse(CodeMalformed, "asset %s: keyword %s is not allowed in contract schemas", name, at)
		}
	}
	return nil
}

func checkSubschema(name, at string, raw json.RawMessage, checked map[string]bool) error {
	checked[at] = true
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "true" || trimmed == "false" {
		return nil
	}
	m, err := strictObject(raw)
	if err != nil {
		return refuse(CodeMalformed, "asset %s: %s is not a schema: %v", name, at, err)
	}
	return checkSchema(name, at, m, false, checked)
}
