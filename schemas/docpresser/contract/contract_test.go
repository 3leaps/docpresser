package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

func sub(t *testing.T, dir string) fs.FS {
	t.Helper()
	f, err := fs.Sub(os.DirFS("testdata"), dir)
	if err != nil {
		t.Fatal(err)
	}
	return f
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

func TestRefClosure(t *testing.T) {
	assets, err := RefClosure(sub(t, "good"), []string{"root.schema.json"})
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 2 || assets[0].Name != "defs/item.schema.json" || assets[1].Name != "root.schema.json" {
		t.Fatalf("closure %+v", assets)
	}
	_, err = RefClosure(sub(t, "external"), []string{"root.schema.json"})
	wantCode(t, err, CodeMalformed)
	_, err = RefClosure(sub(t, "escape"), []string{"root.schema.json"})
	wantCode(t, err, CodeMalformed)
	_, err = RefClosure(sub(t, "good"), []string{"missing.schema.json"})
	wantCode(t, err, CodeMalformed)
}

func goodEntry(t *testing.T) Entry {
	t.Helper()
	assets, err := RefClosure(sub(t, "good"), []string{"root.schema.json"})
	if err != nil {
		t.Fatal(err)
	}
	digest, err := Digest(sampleID, assets)
	if err != nil {
		t.Fatal(err)
	}
	return Entry{ID: sampleID, SHA256: digest, FS: sub(t, "good"), Roots: []string{"root.schema.json"}}
}

func TestRegistryResolveFailsClosed(t *testing.T) {
	e := goodEntry(t)
	reg, err := NewRegistry(e)
	if err != nil {
		t.Fatal(err)
	}
	c, err := reg.Resolve(Ref{ID: "docpresser.sample/1", SHA256: e.SHA256})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate("root.schema.json", map[string]any{"item": json.Number("3")}); err != nil {
		t.Fatalf("valid document refused: %v", err)
	}
	if err := c.Validate("root.schema.json", map[string]any{"item": json.Number("-1")}); err == nil {
		t.Fatal("document violating the referenced schema accepted")
	}

	_, err = reg.Resolve(Ref{ID: "docpresser.sample/2", SHA256: e.SHA256})
	wantCode(t, err, CodeUnsupported)
	other := strings.Repeat("0", 64)
	_, err = reg.Resolve(Ref{ID: "docpresser.sample/1", SHA256: other})
	wantCode(t, err, CodeDigestMismatch)
	_, err = reg.Resolve(Ref{ID: "docpresser.sample/1", SHA256: strings.ToUpper(e.SHA256)})
	wantCode(t, err, CodeMalformed)
	_, err = reg.Resolve(Ref{ID: "sample/1", SHA256: e.SHA256})
	wantCode(t, err, CodeMalformed)
}

func TestRegistryRefusesEditedAssets(t *testing.T) {
	e := goodEntry(t)
	// The pinned digest no longer matches the embedded bytes.
	e.SHA256 = strings.Repeat("a", 64)
	_, err := NewRegistry(e)
	wantCode(t, err, CodeDigestMismatch)
}

func TestRegistryRefusesWrongSchemaID(t *testing.T) {
	assets, err := RefClosure(sub(t, "badid"), []string{"root.schema.json"})
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := Digest(sampleID, assets)
	_, err = NewRegistry(Entry{ID: sampleID, SHA256: digest, FS: sub(t, "badid"), Roots: []string{"root.schema.json"}})
	wantCode(t, err, CodeMalformed)
}

func TestRegistryRefusesDuplicatesAndDanglingReads(t *testing.T) {
	e := goodEntry(t)
	_, err := NewRegistry(e, e)
	wantCode(t, err, CodeMalformed)
	e.Reads = []ID{{Component: "absent", Revision: 1}}
	_, err = NewRegistry(e)
	wantCode(t, err, CodeMalformed)
}

func TestAddingAContractLeavesOthersUnchanged(t *testing.T) {
	e := goodEntry(t)
	before, err := NewRegistry(e)
	if err != nil {
		t.Fatal(err)
	}
	campaignID := ID{Component: "campaign", Revision: 1}
	campaignDigest, _ := Digest(campaignID, nil)
	after, err := NewRegistry(e, Entry{ID: campaignID, SHA256: campaignDigest, Reads: []ID{sampleID}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := before.Lookup(sampleID)
	a, _ := after.Lookup(sampleID)
	if a.SHA256 != b.SHA256 {
		t.Fatal("adding a contract changed an existing contract digest")
	}
	if _, err := after.Resolve(b.Ref()); err != nil {
		t.Fatalf("existing reference no longer resolves: %v", err)
	}
}

func TestCheckReads(t *testing.T) {
	e := goodEntry(t)
	readerID := ID{Component: "reader", Revision: 1}
	readerDigest, _ := Digest(readerID, nil)
	strangerID := ID{Component: "stranger", Revision: 1}
	strangerDigest, _ := Digest(strangerID, nil)
	reg, err := NewRegistry(e,
		Entry{ID: readerID, SHA256: readerDigest, Reads: []ID{sampleID}},
		Entry{ID: strangerID, SHA256: strangerDigest})
	if err != nil {
		t.Fatal(err)
	}
	reader, _ := reg.Lookup(readerID)
	sample, _ := reg.Lookup(sampleID)
	stranger, _ := reg.Lookup(strangerID)
	if err := reg.CheckReads(reader, sample); err != nil {
		t.Fatal(err)
	}
	wantCode(t, reg.CheckReads(reader, stranger), CodeIncompatible)
	wantCode(t, reg.CheckReads(sample, reader), CodeIncompatible)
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
		{"repeated contract id", `{"contract":{"id":"docpresser.pack/2","id":"docpresser.pack/1","sha256":"` + good + `"}}`, CodeMalformed},
		{"null id", `{"contract":{"id":null,"sha256":"` + good + `"}}`, CodeMalformed},
		{"contract not object", `{"contract":"docpresser.pack/1"}`, CodeMalformed},
		{"bad digest", `{"contract":{"id":"docpresser.pack/1","sha256":"xyz"}}`, CodeMalformed},
		{"repeated contract key", `{"contract":{"id":"docpresser.pack/1","sha256":"` + good + `"},"contract":{"id":"docpresser.pack/9","sha256":"` + good + `"}}`, CodeMalformed},
		{"trailing data", `{"contract":{"id":"docpresser.pack/1","sha256":"` + good + `"}} {}`, CodeMalformed},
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
