package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Error codes for artifact payloads (as distinct from their contract identity).
const (
	// CodeArtifactMalformed: the bytes are not exactly one JSON value that
	// every reader decodes the same way.
	CodeArtifactMalformed = "artifact_malformed"
	// CodeArtifactInvalid: the value does not satisfy the contract's schema or
	// does not map exactly onto the Go type it is read into.
	CodeArtifactInvalid = "artifact_invalid"
)

// Limits on one artifact document.
const (
	MaxDocumentBytes = 4 << 20
	maxDepth         = 64
	maxValues        = 131_072
)

// CheckStrict refuses a document that is not exactly one JSON value, or that
// two readers could decode differently: invalid UTF-8, an escaped unpaired
// surrogate (encoding/json silently replaces it), a member name repeated in
// any object, data after the value, more than 64 levels of nesting, more than
// 131072 values, or more than MaxDocumentBytes.
func CheckStrict(doc []byte) error {
	if len(doc) > MaxDocumentBytes {
		return refuse(CodeArtifactMalformed, "document exceeds %d bytes", MaxDocumentBytes)
	}
	if !utf8.Valid(doc) {
		return refuse(CodeArtifactMalformed, "document is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	values := 0
	if err := consumeStrict(dec, "", 0, &values); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return refuse(CodeArtifactMalformed, "document has data after the JSON value")
	}
	return checkEscapes(doc)
}

func consumeStrict(dec *json.Decoder, at string, depth int, values *int) error {
	if depth >= maxDepth {
		return refuse(CodeArtifactMalformed, "nesting exceeds %d levels at %q", maxDepth, at)
	}
	*values++
	if *values > maxValues {
		return refuse(CodeArtifactMalformed, "document has more than %d values", maxValues)
	}
	tok, err := dec.Token()
	if err != nil {
		return refuse(CodeArtifactMalformed, "invalid JSON at %q: %v", at, err)
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return refuse(CodeArtifactMalformed, "invalid JSON at %q: %v", at, err)
			}
			key, _ := keyTok.(string)
			if seen[key] {
				return refuse(CodeArtifactMalformed, "member %q repeated at %q", key, at)
			}
			seen[key] = true
			if err := consumeStrict(dec, at+"/"+pointerToken(key), depth+1, values); err != nil {
				return err
			}
		}
	case '[':
		for i := 0; dec.More(); i++ {
			if err := consumeStrict(dec, at+"/"+strconv.Itoa(i), depth+1, values); err != nil {
				return err
			}
		}
	default:
		return refuse(CodeArtifactMalformed, "invalid JSON at %q", at)
	}
	if _, err := dec.Token(); err != nil {
		return refuse(CodeArtifactMalformed, "invalid JSON at %q: %v", at, err)
	}
	return nil
}

// checkEscapes refuses \u escapes that encode an unpaired UTF-16 surrogate.
// It runs after the document parsed, so strings and escapes are well formed.
func checkEscapes(doc []byte) error {
	inString := false
	for i := 0; i < len(doc); i++ {
		switch c := doc[i]; {
		case c == '"':
			inString = !inString
		case c == '\\' && inString:
			i++
			if i >= len(doc) || doc[i] != 'u' {
				continue
			}
			r, ok := hex4(doc, i+1)
			if !ok {
				return refuse(CodeArtifactMalformed, "invalid \\u escape at byte %d", i-1)
			}
			i += 4
			switch {
			case r >= 0xDC00 && r <= 0xDFFF:
				return refuse(CodeArtifactMalformed, "unpaired surrogate escape at byte %d", i-5)
			case r >= 0xD800 && r <= 0xDBFF:
				lo, ok := hex4(doc, i+3)
				if i+2 >= len(doc) || doc[i+1] != '\\' || doc[i+2] != 'u' || !ok || lo < 0xDC00 || lo > 0xDFFF {
					return refuse(CodeArtifactMalformed, "unpaired surrogate escape at byte %d", i-5)
				}
				i += 6
			}
		}
	}
	return nil
}

func hex4(doc []byte, at int) (rune, bool) {
	if at < 0 || at+4 > len(doc) {
		return 0, false
	}
	var r rune
	for _, c := range doc[at : at+4] {
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return r, true
}

// Decode reads one artifact written under this contract: it applies
// CheckStrict, validates the value against the root schema, and decodes it
// into v. Member names must equal a field's JSON name exactly at every depth
// (encoding/json alone also accepts names that differ in case) and unknown
// members are refused.
func (c *Contract) Decode(root string, doc []byte, v any) error {
	if err := CheckStrict(doc); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return refuse(CodeArtifactMalformed, "decode: %v", err)
	}
	if err := c.Validate(root, generic); err != nil {
		return refuse(CodeArtifactInvalid, "%s %s: %v", c.id, root, err)
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("contract decode needs a non-nil pointer, got %T", v)
	}
	if err := exactMembers(generic, rv.Type().Elem(), ""); err != nil {
		return err
	}
	dec = json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return refuse(CodeArtifactInvalid, "decode into %T: %v", v, err)
	}
	return nil
}

var (
	rawMessageType  = reflect.TypeOf(json.RawMessage(nil))
	unmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()
)

// exactMembers walks a decoded value alongside the Go type it will be decoded
// into and refuses any object member whose name is not exactly the JSON name
// of a field. Types with their own UnmarshalJSON are refused for objects:
// they would decide member names themselves.
func exactMembers(val any, t reflect.Type, at string) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == rawMessageType || t.Kind() == reflect.Interface {
		return nil
	}
	obj, isObject := val.(map[string]any)
	if isObject && (t.Implements(unmarshalerType) || reflect.PointerTo(t).Implements(unmarshalerType)) {
		return fmt.Errorf("contract decode: %s implements json.Unmarshaler and cannot be checked for exact member names", t)
	}
	switch t.Kind() {
	case reflect.Struct:
		if !isObject {
			return nil // the typed decode reports the mismatch
		}
		fields := jsonFields(t)
		for key, sub := range obj {
			ft, ok := fields[key]
			if !ok {
				return refuse(CodeArtifactInvalid, "member %q at %q is not a field of %s (names match exactly)", key, at, t)
			}
			if err := exactMembers(sub, ft, at+"/"+pointerToken(key)); err != nil {
				return err
			}
		}
	case reflect.Map:
		for key, sub := range obj {
			if err := exactMembers(sub, t.Elem(), at+"/"+pointerToken(key)); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		arr, _ := val.([]any)
		for i, sub := range arr {
			if err := exactMembers(sub, t.Elem(), at+"/"+strconv.Itoa(i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// jsonFields maps the JSON member names of a struct to field types: tags,
// "-", unexported fields, and embedded structs whose names an outer field
// hides. Two embedded structs with the same member name at one depth are
// ambiguous to encoding/json, which then treats the name as unknown; the
// typed decode refuses it.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	var embedded []reflect.Type
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		ft := f.Type
		if f.Anonymous && name == "" {
			et := ft
			if et.Kind() == reflect.Pointer {
				et = et.Elem()
			}
			if et.Kind() == reflect.Struct {
				embedded = append(embedded, et)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = ft
	}
	for _, et := range embedded {
		for name, ft := range jsonFields(et) {
			if _, hidden := out[name]; !hidden {
				out[name] = ft
			}
		}
	}
	return out
}
