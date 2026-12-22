package contract

import (
	"encoding/json"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestCheckStrictAccepts(t *testing.T) {
	for name, doc := range map[string]string{
		"object":          `{"a":{"b":[1,{"c":null}]},"d":"x"}`,
		"surrogate pair":  `{"a":"\ud83d\ude00"}`,
		"escaped slash u": `{"a":"\\ud800"}`,
		"escaped quote":   `{"a":"\"\ud800\udc00"}`,
		"case variants":   `{"a":1,"A":2}`,
		"scalar":          `"x"`,
	} {
		if err := CheckStrict([]byte(doc)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCheckStrictRefuses(t *testing.T) {
	deep := strings.Repeat("[", maxDepth+1) + strings.Repeat("]", maxDepth+1)
	big := `"` + strings.Repeat("a", MaxDocumentBytes) + `"`
	for name, tc := range map[string]struct{ doc, want string }{
		"invalid utf-8":       {"{\"a\":\"\xff\"}", "not valid UTF-8"},
		"nested duplicate":    {`{"a":{"b":1,"b":2}}`, `member "b" repeated at "/a"`},
		"duplicate in array":  {`{"a":[{},{"k":1,"k":1}]}`, `member "k" repeated at "/a/1"`},
		"top duplicate":       {`{"a":1,"a":1}`, `member "a" repeated at ""`},
		"trailing value":      {`{} {}`, "data after the JSON value"},
		"trailing garbage":    {`{} x`, "data after the JSON value"},
		"too deep":            {deep, "nesting exceeds"},
		"too big":             {big, "exceeds"},
		"lone high":           {`{"a":"\ud800"}`, "unpaired surrogate"},
		"lone low":            {`{"a":"\udc00"}`, "unpaired surrogate"},
		"high then non-low":   {`{"a":"\ud800A"}`, "unpaired surrogate"},
		"high then high":      {`{"a":"\ud800\ud800"}`, "unpaired surrogate"},
		"lone surrogate key":  {`{"\udfff":1}`, "unpaired surrogate"},
		"high then text":      {`{"a":"\ud800x"}`, "unpaired surrogate"},
		"not json":            {`{"a":}`, "invalid JSON"},
		"empty":               {``, "invalid JSON"},
		"unterminated object": {`{"a":1`, "invalid JSON"},
	} {
		err := CheckStrict([]byte(tc.doc))
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if got := code(t, err); got != CodeArtifactMalformed || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %s containing %q", name, err, CodeArtifactMalformed, tc.want)
		}
	}
}

type decodeItem struct {
	Kind string `json:"kind"`
}

type decodeDoc struct {
	Name  string            `json:"name"`
	Tags  map[string]string `json:"tags"`
	Items []decodeItem      `json:"items"`
}

func decodeContract(t *testing.T) *Contract {
	t.Helper()
	e := entryFor(t, "decode")
	reg, err := NewRegistry(e)
	if err != nil {
		t.Fatal(err)
	}
	c, err := reg.Lookup(sampleID)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDecodeExact(t *testing.T) {
	c := decodeContract(t)
	var got decodeDoc
	doc := `{"name":"n","tags":{"a":"1","A":"2"},"items":[{"kind":"k"}]}`
	if err := c.Decode("root.schema.json", []byte(doc), &got); err != nil {
		t.Fatal(err)
	}
	// Map keys are data: names that differ only in case stay distinct.
	if got.Name != "n" || got.Tags["a"] != "1" || got.Tags["A"] != "2" || len(got.Items) != 1 || got.Items[0].Kind != "k" {
		t.Fatalf("decoded %+v", got)
	}
}

func TestDecodeRefusesInexactMembers(t *testing.T) {
	// Control: encoding/json alone lets a case variant overwrite the field.
	var plain decodeDoc
	if err := json.Unmarshal([]byte(`{"name":"a","Name":"b"}`), &plain); err != nil || plain.Name != "b" {
		t.Fatalf("control: encoding/json no longer aliases case (%v, %q); revisit the exact-member check", err, plain.Name)
	}
	c := decodeContract(t)
	for name, tc := range map[string]struct{ doc, want string }{
		"case alias":         {`{"name":"a","Name":"b"}`, `member "Name" at "" is not a field`},
		"nested case alias":  {`{"name":"a","items":[{"kind":"x","Kind":"y"}]}`, `member "Kind" at "/items/0" is not a field`},
		"lone nested alias":  {`{"name":"a","items":[{"KIND":"y"}]}`, `member "KIND" at "/items/0" is not a field`},
		"unknown member":     {`{"name":"a","extra":1}`, `member "extra" at "" is not a field`},
		"unknown nested":     {`{"name":"a","items":[{"x":1}]}`, `member "x" at "/items/0" is not a field`},
		"schema mismatch":    {`{"name":1}`, "root.schema.json"},
		"missing required":   {`{"items":[]}`, "root.schema.json"},
		"map value mismatch": {`{"name":"a","tags":{"a":1}}`, "root.schema.json"},
	} {
		var got decodeDoc
		err := c.Decode("root.schema.json", []byte(tc.doc), &got)
		if err == nil {
			t.Errorf("%s: accepted as %+v", name, got)
			continue
		}
		if got := code(t, err); got != CodeArtifactInvalid || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %s containing %q", name, err, CodeArtifactInvalid, tc.want)
		}
	}
	// Payload faults are refused before validation.
	var got decodeDoc
	err := c.Decode("root.schema.json", []byte(`{"name":"a","items":[{"kind":"x","kind":"y"}]}`), &got)
	if err == nil || code(t, err) != CodeArtifactMalformed {
		t.Fatalf("nested duplicate: %v", err)
	}
}

type selfDecoding struct{ v string }

func (s *selfDecoding) UnmarshalJSON(b []byte) error { s.v = string(b); return nil }

type selfDecodingSlice []decodeItem

func (s *selfDecodingSlice) UnmarshalJSON(b []byte) error {
	return json.Unmarshal(b, (*[]decodeItem)(s))
}

type textKey string

func (k *textKey) UnmarshalText(b []byte) error { *k = textKey(strings.ToLower(string(b))); return nil }

type loop *loop

type node struct {
	Name string `json:"name"`
	Next *node  `json:"next"`
}

type nameA struct {
	Name string `json:"name"`
}

// Each target type gives encoding/json a freedom exactMembers cannot check,
// so Decode refuses the type before reading any document.
func TestDecodeRefusesUnsafeTargets(t *testing.T) {
	c := decodeContract(t)
	doc := []byte(`{"name":"a","Name":"b"}`)
	var viaInterface any = &decodeDoc{}
	targets := map[string]any{
		"interface": &viaInterface,
		"raw message field": &struct {
			Items json.RawMessage `json:"items"`
		}{},
		"self-decoding object": &struct {
			Items []selfDecoding `json:"items"`
		}{},
		"self-decoding slice": &struct {
			Items selfDecodingSlice `json:"items"`
		}{},
		"embedded struct": &struct {
			nameA
			Upper string `json:"NAME"`
		}{},
		"fields differing in case": &struct {
			Name  string `json:"name"`
			Upper string `json:"NAME"`
		}{},
		"fixed array": &struct {
			Items [0]decodeItem `json:"items"`
		}{},
		"numeric map key": &struct {
			Tags map[int]string `json:"tags"`
		}{},
		"text map key": &struct {
			Tags map[textKey]string `json:"tags"`
		}{},
		"pointer loop": new(loop),
		"bytes": &struct {
			Name []byte `json:"name"`
		}{},
		"string option": &struct {
			Name *int `json:"name,string"`
		}{},
		"string option 2": &struct {
			Name float64 `json:"name,omitempty,string"`
		}{},
		"json number": &struct {
			Name json.Number `json:"name"`
		}{},
		"json numbers": &struct {
			Tags map[string]json.Number `json:"tags"`
		}{},
		"untagged field": &struct{ Name string }{},
		"uppercase tag": &struct {
			Name string `json:"Name"`
		}{},
		// encoding/json discards a tag name containing a combining mark and
		// routes the member by folded lookup to another field.
		"overwrite route": &struct {
			Name   string `json:"name"`
			First  string `json:"\u03b9"`
			Second string `json:"\u0345"`
		}{},
		"null route": &struct {
			First  int  `json:"\u03b9"`
			Second *int `json:"\u0345"`
		}{},
		"underflow route": &struct {
			First  float64 `json:"\u03b9"`
			Second int     `json:"\u0345"`
		}{},
		"nested alias route": &struct {
			First  decodeItem        `json:"\u03b9"`
			Second map[string]string `json:"\u0345"`
		}{},
		"mismatch route": &struct {
			First  bool   `json:"\u03b9"`
			Second string `json:"\u0345"`
		}{},
	}
	for name, v := range targets {
		err := c.Decode("root.schema.json", doc, v)
		if err == nil || !strings.Contains(err.Error(), "contract decode") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if got := viaInterface.(*decodeDoc).Name; got != "" {
		t.Fatalf("interface target was written: %q", got)
	}
}

func TestDecodeRecursiveTarget(t *testing.T) {
	if err := checkTarget(reflect.TypeOf(node{})); err != nil {
		t.Fatal(err)
	}
	// The walk follows the value, not the type.
	deep := strings.Repeat(`{"next":`, maxDepth-2) + `{}` + strings.Repeat(`}`, maxDepth-2)
	var n node
	if err := exactMembers(mustGeneric(t, deep), reflect.TypeOf(n), ""); err != nil {
		t.Fatal(err)
	}
	if err := exactMembers(mustGeneric(t, `{"next":{"Next":{}}}`), reflect.TypeOf(n), ""); err == nil {
		t.Fatal("nested case alias accepted")
	}
}

func mustGeneric(t *testing.T, doc string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(doc))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestFloatFieldsKeepTheirValue(t *testing.T) {
	type f64 struct {
		X float64 `json:"x"`
	}
	type f32 struct {
		X float32 `json:"x"`
	}
	for name, tc := range map[string]struct {
		doc string
		typ reflect.Type
		ok  bool
	}{
		"float64 underflow":     {`{"x":1e-400}`, reflect.TypeOf(f64{}), false},
		"float64 underflow dec": {`{"x":0.0000000000000000000000000000000000000000000001e-300}`, reflect.TypeOf(f64{}), false},
		"float32 underflow":     {`{"x":1e-50}`, reflect.TypeOf(f32{}), false},
		"float32 overflow":      {`{"x":1e39}`, reflect.TypeOf(f32{}), false},
		"float64 overflow":      {`{"x":1e309}`, reflect.TypeOf(f64{}), false},
		"zero":                  {`{"x":0}`, reflect.TypeOf(f64{}), true},
		"zero exponent":         {`{"x":0.000e5}`, reflect.TypeOf(f64{}), true},
		"small":                 {`{"x":1e-300}`, reflect.TypeOf(f64{}), true},
		"float32 small":         {`{"x":1e-30}`, reflect.TypeOf(f32{}), true},
	} {
		err := exactMembers(mustGeneric(t, tc.doc), tc.typ, "")
		if (err == nil) != tc.ok {
			t.Errorf("%s: got %v, want ok=%v", name, err, tc.ok)
		}
	}
}

func TestCheckStrictBoundsNumbers(t *testing.T) {
	for name, tc := range map[string]struct {
		doc string
		ok  bool
	}{
		"huge exponent":       {`{"a":1e1000001}`, false},
		"huge negative":       {`{"a":1e-1000001}`, false},
		"exponent overflow":   {`{"a":1e99999999999999999999}`, false},
		"long literal":        {`{"a":1` + strings.Repeat("0", maxNumberLength) + `}`, false},
		"bound exponent":      {`{"a":1e1000}`, true},
		"bound negative":      {`{"a":1E-1000}`, true},
		"plus exponent":       {`{"a":1e+20}`, true},
		"nested huge in list": {`{"a":[1,2,3e5000]}`, false},
	} {
		err := CheckStrict([]byte(tc.doc))
		if (err == nil) != tc.ok {
			t.Errorf("%s: got %v, want ok=%v", name, err, tc.ok)
		}
	}
}

func TestValidatorPanicIsAnError(t *testing.T) {
	if err := validate(nil, map[string]any{}); err == nil || !strings.Contains(err.Error(), "schema validator failed") {
		t.Fatalf("got %v", err)
	}
}

type namedString string

func TestDecodeAcceptsNamedStrings(t *testing.T) {
	c := decodeContract(t)
	var got struct {
		Name namedString `json:"name"`
	}
	if err := c.Decode("root.schema.json", []byte(`{"name":"42"}`), &got); err != nil || got.Name != "42" {
		t.Fatalf("got %q, %v", got.Name, err)
	}
}

// Nothing already in the destination survives a decode, and a failed decode
// leaves it unchanged.
func TestDecodeReplacesDestination(t *testing.T) {
	c := decodeContract(t)
	type item struct {
		Kind string `json:"kind"`
		Note string `json:"note"`
	}
	type target struct {
		Name  string            `json:"name"`
		Tags  map[string]string `json:"tags"`
		Items []item            `json:"items"`
		Next  *target           `json:"next"`
	}
	shared := &target{Name: "shared"}
	dst := target{Name: "old", Tags: map[string]string{"stale": "x"}, Items: []item{{Kind: "k", Note: "stale"}}, Next: shared}
	doc := `{"name":"n","tags":{"a":"1"},"items":[{"kind":"k2"}]}`
	if err := c.Decode("root.schema.json", []byte(doc), &dst); err != nil {
		t.Fatal(err)
	}
	if dst.Name != "n" || len(dst.Tags) != 1 || dst.Tags["stale"] != "" || dst.Items[0].Note != "" || dst.Next != nil || shared.Name != "shared" {
		t.Fatalf("stale state survived: %+v (shared %+v)", dst, shared)
	}
	before := dst
	if err := c.Decode("root.schema.json", []byte(`{"name":"n","Name":"m"}`), &dst); err == nil {
		t.Fatal("accepted")
	}
	if dst.Name != before.Name || dst.Tags["a"] != "1" {
		t.Fatalf("failed decode changed the destination: %+v", dst)
	}
}

func TestNullOnlyForNullableTargets(t *testing.T) {
	type inner struct {
		Kind string `json:"kind"`
	}
	type target struct {
		S   string            `json:"s"`
		I   int               `json:"i"`
		B   bool              `json:"b"`
		St  inner             `json:"st"`
		P   *inner            `json:"p"`
		M   map[string]string `json:"m"`
		L   []string          `json:"l"`
		LS  []inner           `json:"ls"`
		MS  map[string]int    `json:"ms"`
		LP  []*inner          `json:"lp"`
		PSc *int              `json:"psc"`
	}
	typ := reflect.TypeOf(target{})
	for doc, ok := range map[string]bool{
		`{"s":null}`:        false,
		`{"i":null}`:        false,
		`{"b":null}`:        false,
		`{"st":null}`:       false,
		`{"m":{"a":null}}`:  false,
		`{"l":[null]}`:      false,
		`{"ls":[null]}`:     false,
		`{"ms":{"a":null}}`: false,
		`{"p":null}`:        true,
		`{"m":null}`:        true,
		`{"l":null}`:        true,
		`{"lp":[null]}`:     true,
		`{"psc":null}`:      true,
	} {
		err := exactMembers(mustGeneric(t, doc), typ, "")
		if (err == nil) != ok {
			t.Errorf("%s: got %v, want ok=%v", doc, err, ok)
		}
	}
}

// A tag name encoding/json considers invalid is discarded, and the member is
// routed to another field by case-folded lookup.
func TestInvalidTagNamesCannotRouteMembers(t *testing.T) {
	type route struct {
		Name   string `json:"name"`
		First  string `json:"ι"`
		Second string `json:"ͅ"`
	}
	doc := []byte(`{"name":"n","ι":"a","ͅ":"b"}`)
	// Control: Go 1.26 (the module baseline) routes "ͅ" to First; later
	// encoding/json releases may not. The refusal below holds either way.
	var plain route
	if err := json.Unmarshal(doc, &plain); err != nil {
		t.Fatal(err)
	}
	if plain.First == "b" && plain.Second == "" {
		t.Logf("%s routes the member to First", runtime.Version())
	} else if strings.HasPrefix(runtime.Version(), "go1.26.") {
		t.Fatalf("control: %s no longer routes this member (%+v); revisit the tag-name rule", runtime.Version(), plain)
	}
	if err := exactMembers(mustGeneric(t, string(doc)), reflect.TypeOf(route{}), ""); err != nil {
		t.Fatalf("control: the exact-name walk alone sees distinct fields: %v", err)
	}
	var got route
	err := decodeContract(t).Decode("root.schema.json", doc, &got)
	if err == nil || !strings.Contains(err.Error(), "explicit json tag") {
		t.Fatalf("got %v (%+v)", err, got)
	}
}
