package contract

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v5"
)

func code(t *testing.T, err error) string {
	t.Helper()
	var ce *Error
	if !errors.As(err, &ce) {
		t.Fatalf("error %v is not a contract error", err)
	}
	return ce.Code
}

func wantCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("got no error, want %s", want)
	}
	if got := code(t, err); got != want {
		t.Fatalf("got %s (%v), want %s", got, err, want)
	}
}

func hexSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

var sampleID = ID{Component: "sample", Revision: 1}

func TestManifestExactBytes(t *testing.T) {
	got, err := Manifest(sampleID, []Asset{{Name: "b.json", Data: []byte("B")}, {Name: "a/x.json", Data: []byte("A")}})
	if err != nil {
		t.Fatal(err)
	}
	want := "docpresser-contract-manifest/1\n" +
		"component sample/1\n" +
		hexSum([]byte("A")) + "  a/x.json\n" +
		hexSum([]byte("B")) + "  b.json\n"
	if string(got) != want {
		t.Fatalf("manifest\n%q\nwant\n%q", got, want)
	}
	behavior, err := Manifest(ID{Component: "comparator", Revision: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(behavior) != "docpresser-contract-manifest/1\ncomponent comparator/1\n" {
		t.Fatalf("behavior-only manifest %q", behavior)
	}
}

func TestManifestOrderIndependentAndFramed(t *testing.T) {
	a := []Asset{{Name: "a.json", Data: []byte("1")}, {Name: "b.json", Data: []byte("2")}}
	b := []Asset{a[1], a[0]}
	da, _ := Digest(sampleID, a)
	db, _ := Digest(sampleID, b)
	if da != db {
		t.Fatal("digest depends on asset order")
	}
	// Same bytes under another revision or component differ.
	d2, _ := Digest(ID{Component: "sample", Revision: 2}, a)
	d3, _ := Digest(ID{Component: "other", Revision: 1}, a)
	if da == d2 || da == d3 {
		t.Fatal("digest does not bind the component and revision")
	}
	// Moving bytes between names changes the digest.
	swapped := []Asset{{Name: "a.json", Data: []byte("2")}, {Name: "b.json", Data: []byte("1")}}
	if ds, _ := Digest(sampleID, swapped); ds == da {
		t.Fatal("digest does not bind names to bytes")
	}
}

func TestManifestRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"", "A.json", "/a.json", "a//b.json", "./a.json", "a/../b.json", "..", "a b.json", "a\\b.json", "é.json", "a.json/"} {
		if _, err := Manifest(sampleID, []Asset{{Name: name}}); err == nil {
			t.Errorf("name %q accepted", name)
		} else {
			wantCode(t, err, CodeMalformed)
		}
	}
	_, err := Manifest(sampleID, []Asset{{Name: "a.json"}, {Name: "a.json"}})
	wantCode(t, err, CodeMalformed)
}

func TestParseID(t *testing.T) {
	id, err := ParseID("docpresser.run-manifest/12")
	if err != nil || id != (ID{Component: "run-manifest", Revision: 12}) || id.String() != "docpresser.run-manifest/12" {
		t.Fatalf("ParseID = %+v, %v", id, err)
	}
	for _, s := range []string{"", "docpresser.pack/0", "docpresser.pack/01", "docpresser.Pack/1", "docpresser/v0", "docpresser.pack/1 ", "other.pack/1", "docpresser.-x/1", "docpresser.pack/-1"} {
		_, err := ParseID(s)
		wantCode(t, err, CodeMalformed)
	}
}

//go:embed testdata
var fixtures embed.FS

func entryFor(t *testing.T, dir string) Entry {
	t.Helper()
	e := Entry{ID: sampleID, Assets: fixtures, Dir: "testdata/" + dir, Roots: []string{"root.schema.json"}}
	assets, err := readAssets(e)
	if err != nil {
		t.Fatal(err)
	}
	if e.SHA256, err = Digest(sampleID, assets); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestRegistryResolveFailsClosed(t *testing.T) {
	e := entryFor(t, "good")
	reg, err := NewRegistry(e)
	if err != nil {
		t.Fatal(err)
	}
	c, err := reg.Resolve(Ref{ID: "docpresser.sample/1", SHA256: e.SHA256})
	if err != nil {
		t.Fatal(err)
	}
	if names := c.Assets(); len(names) != 2 || names[0].Name != "defs/item.schema.json" || names[1].Name != "root.schema.json" {
		t.Fatalf("assets %+v", names)
	}
	valid := map[string]any{"item": json.Number("3"), "$ref": "literal"}
	if err := c.Validate("root.schema.json", valid); err != nil {
		t.Fatalf("valid document refused: %v", err)
	}
	if err := c.Validate("root.schema.json", map[string]any{"item": json.Number("-1")}); err == nil {
		t.Fatal("document violating the referenced schema accepted")
	}
	if err := c.Validate("root.schema.json", map[string]any{"item": json.Number("1"), "$ref": "other"}); err == nil {
		t.Fatal("literal $ref property not validated as data")
	}

	_, err = reg.Resolve(Ref{ID: "docpresser.sample/2", SHA256: e.SHA256})
	wantCode(t, err, CodeUnsupported)
	_, err = reg.Resolve(Ref{ID: "docpresser.sample/1", SHA256: strings.Repeat("0", 64)})
	wantCode(t, err, CodeDigestMismatch)
	_, err = reg.Resolve(Ref{ID: "docpresser.sample/1", SHA256: strings.ToUpper(e.SHA256)})
	wantCode(t, err, CodeMalformed)
	_, err = reg.Resolve(Ref{ID: "sample/1", SHA256: e.SHA256})
	wantCode(t, err, CodeMalformed)
	_, err = reg.Resolve(Ref{})
	wantCode(t, err, CodeMalformed)
}

func TestRegistryRefusesEditedAssets(t *testing.T) {
	e := entryFor(t, "good")
	e.SHA256 = strings.Repeat("a", 64)
	_, err := NewRegistry(e)
	wantCode(t, err, CodeDigestMismatch)
}

// Each fixture breaks one rule of the closed schema subset or of the asset
// closure; registration refuses it before any artifact can name it.
func TestRegistryRefusesSchemasOutsideTheContract(t *testing.T) {
	for dir, want := range map[string]string{
		"external":   "is not a plain reference",
		"escape":     "is not one of the contract's assets",
		"metaschema": "is not a plain reference",
		"dynamic":    "keyword /$dynamicRef is not allowed",
		"nestedid":   "/properties/x/$id is only allowed at the file root",
		"badid":      "$id must be",
		"caseid":     "differs in case",
		"caseid2":    "differs in case",
		"noid":       "$id must be",
		"draft7":     "$schema must be",
		"stray":      "unused.schema.json is not reached",
		"unknown":    "keyword /x-extra is not allowed",
		// format is an annotation by default; contracts assert with pattern.
		"format": "keyword /properties/at/format is not allowed",
		// A $ref may only target a location checked as a schema, including
		// references the compiler resolves and then discards.
		"refdefault":   "does not target a location checked as a schema",
		"refexamples":  "does not target a location checked as a schema",
		"refconst":     "does not target a location checked as a schema",
		"refenum":      "does not target a location checked as a schema",
		"refcontainer": "does not target a location checked as a schema",
		"refdefs":      "does not target a location checked as a schema",
		"crossdefs":    "is not a plain reference",
		// Escaped pointers are refused: the compiler and a decoder can
		// disagree on the location they name.
		"encslash":      "is not a plain reference",
		"enctilde":      "is not a plain reference",
		"tildeplain":    "is not a plain reference",
		"crossenc":      "is not a plain reference",
		"crossdefault":  "does not target a location checked as a schema",
		"contentschema": "keyword /content",
	} {
		_, err := NewRegistry(entryFor(t, dir))
		if err == nil {
			t.Errorf("%s: registered", dir)
			continue
		}
		if got := code(t, err); got != CodeMalformed || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s containing %q", dir, err, CodeMalformed, want)
		}
	}
}

// The compiled-graph audit is a second layer behind the source $ref check;
// exercise it directly on graphs the source check would have refused.
func TestWalkCompiledRefusesUncheckedLocations(t *testing.T) {
	base := SchemaBaseURL + "sample/1/"
	for dir, want := range map[string]string{
		"metaschema": "outside its assets",
		"refdefault": "#/default as a schema",
		"refdefs":    "#/$defs as a schema",
		"encslash":   "#/$defs/a%2Fproperties/default as a schema",
	} {
		data, err := fixtures.ReadFile("testdata/" + dir + "/root.schema.json")
		if err != nil {
			t.Fatal(err)
		}
		ap, err := checkAssetPolicy("root.schema.json", data, base+"root.schema.json")
		if err != nil {
			t.Fatalf("%s: policy: %v", dir, err)
		}
		compiler := jsonschema.NewCompiler()
		compiler.Draft = jsonschema.Draft2020
		if err := compiler.AddResource(base+"root.schema.json", bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		v, err := compiler.Compile(base + "root.schema.json")
		if err != nil {
			t.Fatalf("%s: compile: %v", dir, err)
		}
		err = walkCompiled(sampleID, v, map[string]map[string]bool{base + "root.schema.json": ap.checked}, map[string]bool{})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", dir, err, want)
		}
	}
}

func TestRegistryRefusesDuplicatesAndDanglingReads(t *testing.T) {
	e := entryFor(t, "good")
	_, err := NewRegistry(e, e)
	wantCode(t, err, CodeMalformed)
	e.Reads = []ID{{Component: "absent", Revision: 1}}
	_, err = NewRegistry(e)
	wantCode(t, err, CodeMalformed)
}

func behaviorEntry(t *testing.T, component string, reads ...ID) Entry {
	t.Helper()
	id := ID{Component: component, Revision: 1}
	digest, err := Digest(id, nil)
	if err != nil {
		t.Fatal(err)
	}
	return Entry{ID: id, SHA256: digest, Reads: reads}
}

func TestAddingAContractLeavesOthersUnchanged(t *testing.T) {
	e := entryFor(t, "good")
	before, err := NewRegistry(e)
	if err != nil {
		t.Fatal(err)
	}
	after, err := NewRegistry(e, behaviorEntry(t, "campaign", sampleID))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := before.Lookup(sampleID)
	a, _ := after.Lookup(sampleID)
	if a.SHA256() != b.SHA256() {
		t.Fatal("adding a contract changed an existing contract digest")
	}
	if _, err := after.Resolve(b.Ref()); err != nil {
		t.Fatalf("existing reference no longer resolves: %v", err)
	}
}

func TestCheckReads(t *testing.T) {
	readerID := ID{Component: "reader", Revision: 1}
	reg, err := NewRegistry(entryFor(t, "good"), behaviorEntry(t, "reader", sampleID), behaviorEntry(t, "stranger"))
	if err != nil {
		t.Fatal(err)
	}
	reader, _ := reg.Lookup(readerID)
	sample, _ := reg.Lookup(sampleID)
	stranger, _ := reg.Lookup(ID{Component: "stranger", Revision: 1})
	if err := reg.CheckReads(reader, sample); err != nil {
		t.Fatal(err)
	}
	wantCode(t, reg.CheckReads(reader, stranger), CodeIncompatible)
	wantCode(t, reg.CheckReads(sample, reader), CodeIncompatible)

	// Contracts that are not this registry's own are refused even when the
	// id is one the reader declares.
	other, err := NewRegistry(entryFor(t, "good"))
	if err != nil {
		t.Fatal(err)
	}
	foreign, _ := other.Lookup(sampleID)
	wantCode(t, reg.CheckReads(reader, foreign), CodeUnsupported)
	wantCode(t, reg.CheckReads(reader, &Contract{id: sampleID}), CodeUnsupported)
	wantCode(t, reg.CheckReads(reader, nil), CodeUnsupported)
}

func TestContractAssetsAreCopies(t *testing.T) {
	reg, err := NewRegistry(entryFor(t, "good"))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := reg.Lookup(sampleID)
	assets := c.Assets()
	assets[0].Data[0] ^= 0xff
	assets[0].Name = "changed"
	again := c.Assets()
	if again[0].Name != "defs/item.schema.json" || again[0].Data[0] == assets[0].Data[0] {
		t.Fatal("Assets exposes the contract's own storage")
	}
}

func TestIdentify(t *testing.T) {
	good := strings.Repeat("ab", 32)
	ref, err := Identify([]byte(`{"contract":{"id":"docpresser.pack/1","sha256":"` + good + `"},"case_count":1}`))
	if err != nil || ref != (Ref{ID: "docpresser.pack/1", SHA256: good}) {
		t.Fatalf("Identify = %+v, %v", ref, err)
	}
	cases := []struct {
		name, doc, code string
	}{
		{"legacy v0.2.x", `{"version":"docpresser/v0","schema_sha256":"c70e007c695e3ed8414b66fef079c4edab52900d593e37877ccb328c04e1389d"}`, CodeLegacyV0},
		{"legacy v0.1.0", `{"version":"docpresser/v0","schema_sha256":"30c90f7592b99f37f968e35eb6bf90bcd469d0fe59f38b5af4e93009a1229adc"}`, CodeLegacyV0},
		{"legacy unreleased", `{"version":"docpresser/v0","schema_sha256":"` + good + `"}`, CodeLegacyV0},
		{"missing", `{"version":"docpresser/v1"}`, CodeMissing},
		{"v0 without digest", `{"version":"docpresser/v0"}`, CodeMissing},
		{"contract and legacy digest", `{"contract":{"id":"docpresser.pack/1","sha256":"` + good + `"},"schema_sha256":"` + good + `"}`, CodeContradictory},
		{"contract and v0 version", `{"version":"docpresser/v0","contract":{"id":"docpresser.pack/1","sha256":"` + good + `"}}`, CodeContradictory},
		{"extra contract field", `{"contract":{"id":"docpresser.pack/1","sha256":"` + good + `","x":1}}`, CodeMalformed},
		{"repeated contract id", `{"contract":{"id":"docpresser.pack/2","id":"docpresser.pack/1","sha256":"` + good + `"}}`, CodeArtifactMalformed},
		{"null id", `{"contract":{"id":null,"sha256":"` + good + `"}}`, CodeMalformed},
		{"contract not object", `{"contract":"docpresser.pack/1"}`, CodeMalformed},
		{"bad digest", `{"contract":{"id":"docpresser.pack/1","sha256":"xyz"}}`, CodeMalformed},
		{"repeated contract key", `{"contract":{"id":"docpresser.pack/1","sha256":"` + good + `"},"contract":{"id":"docpresser.pack/9","sha256":"` + good + `"}}`, CodeArtifactMalformed},
		{"trailing data", `{"contract":{"id":"docpresser.pack/1","sha256":"` + good + `"}} {}`, CodeArtifactMalformed},
		{"array", `[]`, CodeMalformed},
	}
	for _, tc := range cases {
		_, err := Identify([]byte(tc.doc))
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		if got := code(t, err); got != tc.code {
			t.Errorf("%s: got %s (%v), want %s", tc.name, got, err, tc.code)
		}
	}
	_, err = Identify([]byte(`{"version":"docpresser/v0","schema_sha256":"c70e007c695e3ed8414b66fef079c4edab52900d593e37877ccb328c04e1389d"}`))
	if !strings.Contains(err.Error(), "docpresser v0.2.5") {
		t.Fatalf("legacy refusal does not name the verifier: %v", err)
	}
}

// Every committed docpresser/v0 fixture is refused as legacy and names the
// release that verifies it; none is re-read under a new contract.
func TestCommittedV0FixturesAreLegacy(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "corpus", "v0", "*", "*", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, f := range files {
		base := filepath.Base(f)
		if base != "pack.json" && base != "run-manifest.json" {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Identify(data)
		if err == nil || code(t, err) != CodeLegacyV0 || !strings.Contains(err.Error(), "docpresser v0.2.5") {
			t.Errorf("%s: %v", f, err)
		}
		checked++
	}
	if checked < 2 {
		t.Fatalf("checked %d v0 fixtures, want the committed set", checked)
	}
}

func TestManifestBindsNormativeVectors(t *testing.T) {
	vec := hexSum([]byte("vectors"))
	assets := []Asset{{Name: "z.json", Data: []byte("Z")}, {Name: "a.json", Data: []byte("A")}}
	got, err := ManifestWithVectors(sampleID, assets, vec)
	if err != nil {
		t.Fatal(err)
	}
	want := "docpresser-contract-manifest/1\n" +
		"component sample/1\n" +
		hexSum([]byte("A")) + "  a.json\n" +
		vec + "  " + VectorsName + "\n" +
		hexSum([]byte("Z")) + "  z.json\n"
	if string(got) != want {
		t.Fatalf("manifest\n%q\nwant\n%q", got, want)
	}
	behavior, err := ManifestWithVectors(ID{Component: "comparator", Revision: 1}, nil, vec)
	if err != nil || string(behavior) != "docpresser-contract-manifest/1\ncomponent comparator/1\n"+vec+"  "+VectorsName+"\n" {
		t.Fatalf("behavior-only manifest with vectors %q, %v", behavior, err)
	}
	plain, _ := Digest(sampleID, assets)
	with, _ := DigestWithVectors(sampleID, assets, vec)
	other, _ := DigestWithVectors(sampleID, assets, hexSum([]byte("other vectors")))
	if plain == with || with == other {
		t.Fatal("the vectors line does not change the digest")
	}
	if same, _ := DigestWithVectors(sampleID, assets, ""); same != plain {
		t.Fatal("no vectors must give the asset-only digest")
	}
	for _, bad := range []string{"x", strings.ToUpper(vec), vec[:63], vec + "0"} {
		if _, err := ManifestWithVectors(sampleID, assets, bad); err == nil {
			t.Errorf("vectors digest %q accepted", bad)
		}
	}
	if _, err := ManifestWithVectors(sampleID, []Asset{{Name: VectorsName, Data: []byte("x")}}, vec); err == nil {
		t.Error("an asset named like the vectors line was accepted")
	}
}
