package semvec

import (
	"strings"
	"testing"

	contracts "github.com/3leaps/docpresser/schemas/docpresser"
	"github.com/3leaps/docpresser/schemas/docpresser/semantics"
)

type vec struct {
	Name string `json:"name"`
}

func TestParseAcceptsAVectorFile(t *testing.T) {
	doc := `{"contract":"docpresser.comparator/1","about":"a","vectors":[{"name":"v"}]}` + "\n \t\n"
	f, err := Parse[vec](contracts.ComparatorV1, []byte(doc), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Vectors) != 1 || f.Vectors[0].Name != "v" {
		t.Fatalf("parsed %+v", f)
	}
}

func TestParseRefuses(t *testing.T) {
	head := `{"contract":"docpresser.comparator/1","about":"a",`
	for name, tc := range map[string]struct{ doc, want string }{
		"empty vectors":              {head + `"vectors":[]}`, "no vectors"},
		"null vectors":               {head + `"vectors":null}`, "no vectors"},
		"omitted vectors":            {`{"contract":"docpresser.comparator/1","about":"a"}`, "no vectors"},
		"closing bracket after":      {head + `"vectors":[{"name":"v"}]}]`, "data after the document"},
		"closing brace after":        {head + `"vectors":[{"name":"v"}]}}`, "data after the document"},
		"second document":            {head + `"vectors":[{"name":"v"}]}{}`, "data after the document"},
		"other contract":             {`{"contract":"docpresser.pack/1","about":"a","vectors":[{"name":"v"}]}`, "names contract"},
		"unknown member":             {head + `"vectors":[{"name":"v","x":1}]}`, "unknown field"},
		"empty file":                 {``, "EOF"},
		"supplementary as normative": {`{"contract":"docpresser.comparator/1","supplementary":2,"about":"a","vectors":[{"name":"v"}]}`, "supplementary version 2, expected 0"},
	} {
		_, err := Parse[vec](contracts.ComparatorV1, []byte(tc.doc), 0)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
}

func TestExpand(t *testing.T) {
	if got, err := Expand("a"+Fill+"b", 3); err != nil || got != "axxxb" {
		t.Fatalf("Expand: %q, %v", got, err)
	}
	if got, err := Expand("ab", 0); err != nil || got != "ab" {
		t.Fatalf("Expand without fill: %q, %v", got, err)
	}
	for _, tc := range []struct {
		s string
		n int
	}{{"ab", 2}, {Fill + Fill, 2}, {Fill, 0}, {Fill, -1}} {
		if _, err := Expand(tc.s, tc.n); err == nil {
			t.Errorf("Expand(%q, %d) accepted", tc.s, tc.n)
		}
	}
}

func TestOutcomeCollapsesTheFill(t *testing.T) {
	got, err := Outcome(map[string]string{"d": "xxxx"}, 4)
	if err != nil || string(got) != `{"d":"`+Fill+`"}` {
		t.Fatalf("Outcome: %s, %v", got, err)
	}
	if got, err := Outcome(map[string]bool{"refused": true}, 4); err != nil || string(got) != `{"refused":true}` {
		t.Fatalf("Outcome without the filled run: %s, %v", got, err)
	}
	if _, err := Outcome(map[string]string{"d": Fill}, 4); err == nil {
		t.Fatal("Outcome accepted a literal placeholder")
	}
}

func TestEqualComparesTheExpandedFill(t *testing.T) {
	want := []byte(`{ "d": "` + Fill + `" }`)
	if ok, _, err := Equal(map[string]string{"d": "xxxx"}, want, 4); err != nil || !ok {
		t.Fatalf("Equal on the filled run: %v, %v", ok, err)
	}
	for name, d := range map[string]string{
		"literal placeholder": Fill,
		"short run":           "xxx",
		"long run":            "xxxxx",
		"empty":               "",
	} {
		if ok, _, err := Equal(map[string]string{"d": d}, want, 4); err != nil || ok {
			t.Errorf("%s: Equal = %v, %v", name, ok, err)
		}
	}
	if _, _, err := Equal(map[string]string{"d": "x"}, want, 0); err == nil {
		t.Error("Equal accepted a placeholder with no fill")
	}
	if _, _, err := Equal(map[string]string{"d": "x"}, []byte(`{"d":"`+Fill+Fill+`"}`), 1); err == nil {
		t.Error("Equal accepted two placeholders")
	}
	if ok, _, err := Equal(map[string]bool{"refused": true}, []byte(`{"refused":true}`), 4); err != nil || !ok {
		t.Errorf("Equal on a refusal with fill: %v, %v", ok, err)
	}
}

func TestMarshalIsASCII(t *testing.T) {
	got, err := Marshal("\u00e9\u2028<\U0001F600", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := `"\u00e9\u2028<\ud83d\ude00"`; string(got) != want {
		t.Fatalf("Marshal: %s, want %s", got, want)
	}
}

func TestFormatRoundTrips(t *testing.T) {
	f := &File[vec]{Contract: "docpresser.comparator/1", About: "a \u00e9", Vectors: []vec{{Name: "v1"}, {Name: "v2"}}}
	data, err := Format(f)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"contract\": \"docpresser.comparator/1\",\n  \"about\": \"a \\u00e9\",\n  \"vectors\": [\n    {\"name\":\"v1\"},\n    {\"name\":\"v2\"}\n  ]\n}\n"
	if string(data) != want {
		t.Fatalf("Format:\n%s\nwant:\n%s", data, want)
	}
	back, err := Parse[vec](contracts.ComparatorV1, data, 0)
	if err != nil || len(back.Vectors) != 2 || back.About != f.About {
		t.Fatalf("round trip: %+v, %v", back, err)
	}
}

func TestBody(t *testing.T) {
	if b, err := Body("", "ff0a", 0); err != nil || string(b) != "\xff\n" {
		t.Fatalf("Body hex: %q, %v", b, err)
	}
	if b, err := Body("a"+Fill, "", 2); err != nil || string(b) != "axx" {
		t.Fatalf("Body ndjson: %q, %v", b, err)
	}
	for _, tc := range []struct {
		nd, hx string
		n      int
	}{{"a", "ff", 0}, {"", "ff", 1}, {"", "zz", 0}, {"", "f", 0}} {
		if _, err := Body(tc.nd, tc.hx, tc.n); err == nil {
			t.Errorf("Body(%q, %q, %d) accepted", tc.nd, tc.hx, tc.n)
		}
	}
}

func TestParseSupplementaryVersion(t *testing.T) {
	doc := []byte(`{"contract":"docpresser.comparator/1","supplementary":2,"about":"a","vectors":[{"name":"v"}]}`)
	if _, err := Parse[vec](contracts.ComparatorV1, doc, 2); err != nil {
		t.Fatal(err)
	}
	for _, v := range []int{0, 1, 3} {
		if _, err := Parse[vec](contracts.ComparatorV1, doc, v); err == nil {
			t.Errorf("version %d accepted a version 2 file", v)
		}
	}
	f := &File[vec]{Contract: "docpresser.comparator/1", Supplementary: 2, About: "a", Vectors: []vec{{Name: "v"}}}
	data, err := Format(f)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := Parse[vec](contracts.ComparatorV1, data, 2); err != nil || back.Supplementary != 2 {
		t.Fatalf("round trip: %+v, %v", back, err)
	}
}

func TestCheckBound(t *testing.T) {
	reg, err := contracts.Registry()
	if err != nil {
		t.Fatal(err)
	}
	cmp, err := reg.Lookup(contracts.ComparatorV1)
	if err != nil {
		t.Fatal(err)
	}
	data, err := semantics.Normative(contracts.ComparatorV1)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkBound(cmp, data); err != nil {
		t.Fatalf("bound vectors refused: %v", err)
	}
	edited := append(append([]byte(nil), data...), ' ')
	if err := checkBound(cmp, edited); err == nil || !strings.Contains(err.Error(), "contract binds") {
		t.Fatalf("edited vectors: %v", err)
	}
	obs, err := reg.Lookup(contracts.ObservationV1)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkBound(obs, data); err == nil || !strings.Contains(err.Error(), "binds no semantic vectors") {
		t.Fatalf("contract without vectors: %v", err)
	}
}
