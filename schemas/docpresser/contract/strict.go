package contract

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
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
	if num, ok := tok.(json.Number); ok {
		return checkNumber(string(num), at)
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

// Number literals are bounded so that exact-rational schema validation never
// meets an exponent its arithmetic refuses.
const (
	maxNumberLength   = 64
	maxNumberExponent = 1000
)

func checkNumber(num, at string) error {
	if len(num) > maxNumberLength {
		return refuse(CodeArtifactMalformed, "number at %q is longer than %d characters", at, maxNumberLength)
	}
	if i := strings.IndexAny(num, "eE"); i >= 0 {
		exp, err := strconv.Atoi(strings.TrimPrefix(num[i+1:], "+"))
		if err != nil || exp > maxNumberExponent || exp < -maxNumberExponent {
			return refuse(CodeArtifactMalformed, "number at %q has an exponent outside +-%d", at, maxNumberExponent)
		}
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

// Check applies CheckStrict to doc and validates it against one of the
// contract's root schemas, without decoding it into a Go value.
func (c *Contract) Check(root string, doc []byte) error {
	_, err := c.checked(root, doc)
	return err
}

func (c *Contract) checked(root string, doc []byte) (any, error) {
	if err := CheckStrict(doc); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, refuse(CodeArtifactMalformed, "decode: %v", err)
	}
	if err := c.Validate(root, generic); err != nil {
		return nil, refuse(CodeArtifactInvalid, "%s %s: %v", c.id, root, err)
	}
	return generic, nil
}

// Decode reads one artifact written under this contract: it applies
// CheckStrict, validates the value against the root schema, and decodes it
// into v. v must point to a contract-safe type (see checkTarget). Member
// names must equal a field's JSON name exactly at every depth (encoding/json
// alone also accepts names that differ in case), unknown members are refused,
// null is refused except for pointers, maps and slices, and a number that a
// float field would round to zero is refused. On success *v is replaced by a
// freshly decoded value; on failure it is unchanged.
func (c *Contract) Decode(root string, doc []byte, v any) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("contract decode needs a non-nil pointer, got %T", v)
	}
	t := rv.Type().Elem()
	if err := checkTarget(t); err != nil {
		return err
	}
	generic, err := c.checked(root, doc)
	if err != nil {
		return err
	}
	if err := exactMembers(generic, t, ""); err != nil {
		return err
	}
	// Decode into a fresh value so nothing already in *v survives unvalidated.
	fresh := reflect.New(t)
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(fresh.Interface()); err != nil {
		return refuse(CodeArtifactInvalid, "decode into %T: %v", v, err)
	}
	rv.Elem().Set(fresh.Elem())
	return nil
}

var (
	jsonNumberType = reflect.TypeOf(json.Number(""))
	// memberName is the only form of field name a contract target may use.
	// encoding/json accepts every such tag and never folds two distinct ones
	// together, so its field lookup and exactMembers agree.
	memberName          = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	jsonUnmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()
	textUnmarshalerType = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()
	targetChecks        sync.Map // reflect.Type -> error (nil when safe)
)

// checkTarget reports whether t is a contract-safe decode target: built only
// from booleans, numbers, strings, structs without embedded fields whose
// decoded fields all carry an explicit lowercase json tag name, slices,
// maps keyed by plain strings, and pointers to non-pointers, with no type
// that decodes itself. For these types encoding/json's only freedom is
// case-insensitive member matching, which exactMembers removes.
func checkTarget(t reflect.Type) error {
	if cached, ok := targetChecks.Load(t); ok {
		err, _ := cached.(error)
		return err
	}
	err := checkType(t, map[reflect.Type]bool{})
	if err != nil {
		err = fmt.Errorf("contract decode: %w", err)
	}
	targetChecks.Store(t, err)
	return err
}

func checkType(t reflect.Type, seen map[reflect.Type]bool) error {
	if seen[t] {
		return nil
	}
	seen[t] = true
	if t == jsonNumberType {
		return fmt.Errorf("%s converts strings to numbers", t)
	}
	if t.Implements(jsonUnmarshalerType) || t.Implements(textUnmarshalerType) ||
		reflect.PointerTo(t).Implements(jsonUnmarshalerType) || reflect.PointerTo(t).Implements(textUnmarshalerType) {
		return fmt.Errorf("%s decodes itself", t)
	}
	switch t.Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return nil
	case reflect.Pointer:
		if t.Elem().Kind() == reflect.Pointer {
			return fmt.Errorf("%s is a pointer to a pointer", t)
		}
		return checkType(t.Elem(), seen)
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return fmt.Errorf("%s decodes from base64", t)
		}
		return checkType(t.Elem(), seen)
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return fmt.Errorf("%s has keys that are not strings", t)
		}
		if err := checkType(t.Key(), seen); err != nil {
			return err
		}
		return checkType(t.Elem(), seen)
	case reflect.Struct:
		names := map[string]string{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.Anonymous {
				return fmt.Errorf("%s embeds %s", t, f.Type)
			}
			name, ok := fieldName(f)
			if !ok {
				continue
			}
			if !memberName.MatchString(name) {
				return fmt.Errorf("%s field %s has member name %q; contract fields need an explicit json tag matching %s", t, f.Name, name, memberName)
			}
			if _, opts, _ := strings.Cut(f.Tag.Get("json"), ","); hasOption(opts, "string") {
				return fmt.Errorf("%s field %s re-parses its value from a string", t, f.Name)
			}
			if prev, dup := names[strings.ToLower(name)]; dup {
				return fmt.Errorf("%s has members %q and %q that differ only in case", t, prev, name)
			}
			names[strings.ToLower(name)] = name
			if err := checkType(f.Type, seen); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("%s (%s) is not a contract-safe decode target", t, t.Kind())
	}
}

func hasOption(opts, want string) bool {
	for _, o := range strings.Split(opts, ",") {
		if o == want {
			return true
		}
	}
	return false
}

// fieldName returns the JSON member name encoding/json decodes into f, or
// false when it decodes none.
func fieldName(f reflect.StructField) (string, bool) {
	if !f.IsExported() {
		return "", false
	}
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", false
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		name = f.Name
	}
	return name, true
}

// exactMembers walks a decoded value alongside its contract-safe target type
// and refuses any object member whose name is not exactly a field's JSON name,
// null for a target that cannot hold it (encoding/json would leave the zero
// value), and any non-zero number that a float field would hold as zero. Recursion
// follows the value, so it is bounded by the document depth limit.
func exactMembers(val any, t reflect.Type, at string) error {
	if val == nil {
		switch t.Kind() {
		case reflect.Pointer, reflect.Map, reflect.Slice:
			return nil
		default:
			return refuse(CodeArtifactInvalid, "null at %q cannot be held by %s", at, t)
		}
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		obj, ok := val.(map[string]any)
		if !ok {
			return nil // the typed decode reports the mismatch
		}
		for key, sub := range obj {
			f, ok := t.FieldByName(structFieldFor(t, key))
			if !ok {
				return refuse(CodeArtifactInvalid, "member %q at %q is not a field of %s (names match exactly)", key, at, t)
			}
			if err := exactMembers(sub, f.Type, at+"/"+pointerToken(key)); err != nil {
				return err
			}
		}
	case reflect.Map:
		obj, _ := val.(map[string]any)
		for key, sub := range obj {
			if err := exactMembers(sub, t.Elem(), at+"/"+pointerToken(key)); err != nil {
				return err
			}
		}
	case reflect.Slice:
		arr, _ := val.([]any)
		for i, sub := range arr {
			if err := exactMembers(sub, t.Elem(), at+"/"+strconv.Itoa(i)); err != nil {
				return err
			}
		}
	case reflect.Float32, reflect.Float64:
		num, ok := val.(json.Number)
		if !ok {
			return nil
		}
		f, err := strconv.ParseFloat(string(num), t.Bits())
		if err != nil {
			return refuse(CodeArtifactInvalid, "number at %q does not fit %s", at, t)
		}
		if f == 0 && nonZeroMantissa(string(num)) {
			return refuse(CodeArtifactInvalid, "number at %q rounds to zero as %s", at, t)
		}
	}
	return nil
}

// structFieldFor returns the Go name of the field whose JSON name is exactly
// key, or "" when there is none.
func structFieldFor(t reflect.Type, key string) string {
	for i := 0; i < t.NumField(); i++ {
		if name, ok := fieldName(t.Field(i)); ok && name == key {
			return t.Field(i).Name
		}
	}
	return ""
}

func nonZeroMantissa(num string) bool {
	mantissa, _, _ := strings.Cut(strings.ToLower(num), "e")
	return strings.ContainsAny(mantissa, "123456789")
}
