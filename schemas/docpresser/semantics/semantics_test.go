package semantics

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

var (
	packV1       = contract.ID{Component: "pack", Revision: 1}
	comparatorV1 = contract.ID{Component: "comparator", Revision: 1}
)

func swap(t *testing.T, fsys fstest.MapFS, pins map[contract.ID]Supplement) {
	t.Helper()
	savedFiles, savedPins := files, supplements
	t.Cleanup(func() { files, supplements = savedFiles, savedPins })
	files, supplements = fsys, pins
}

func TestNormativeReadsTheEmbeddedFile(t *testing.T) {
	for _, id := range []contract.ID{packV1, comparatorV1} {
		data, err := Normative(id)
		if err != nil || len(data) == 0 {
			t.Fatalf("%s: %d bytes, %v", id, len(data), err)
		}
	}
	swap(t, fstest.MapFS{}, nil)
	if _, err := Normative(packV1); err == nil || !strings.Contains(err.Error(), "file does not exist") {
		t.Fatalf("missing normative vectors: %v", err)
	}
}

func TestSupplementaryIsPinnedAndVersioned(t *testing.T) {
	body := []byte("{}\n")
	sum := "ca3d163bab055381827226140568f3bef7eaac187cebd76878e0b63e9e442356"
	swap(t, fstest.MapFS{"pack-1.supplementary.json": {Data: body}}, map[contract.ID]Supplement{packV1: {Version: 3, SHA256: sum}})
	data, version, ok, err := Supplementary(packV1)
	if err != nil || !ok || version != 3 || string(data) != string(body) {
		t.Fatalf("pinned supplement: %q %d %v %v", data, version, ok, err)
	}
	if _, _, ok, err := Supplementary(comparatorV1); ok || err != nil {
		t.Fatalf("unpinned supplement: %v %v", ok, err)
	}
	swap(t, fstest.MapFS{"pack-1.supplementary.json": {Data: []byte("{ }\n")}}, map[contract.ID]Supplement{packV1: {Version: 3, SHA256: sum}})
	if _, _, ok, err := Supplementary(packV1); !ok || err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("edited supplement: %v %v", ok, err)
	}
	swap(t, fstest.MapFS{}, map[contract.ID]Supplement{packV1: {Version: 3, SHA256: sum}})
	if _, _, ok, err := Supplementary(packV1); !ok || err == nil || !strings.Contains(err.Error(), "file does not exist") {
		t.Fatalf("missing supplement: %v %v", ok, err)
	}
}

func TestFileNames(t *testing.T) {
	if NormativeName(comparatorV1) != "comparator-1.json" || SupplementaryName(comparatorV1) != "comparator-1.supplementary.json" {
		t.Fatal(NormativeName(comparatorV1), SupplementaryName(comparatorV1))
	}
	names, err := Files()
	if err != nil || len(names) == 0 {
		t.Fatalf("Files: %v %v", names, err)
	}
}
