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

func TestVectorsMatchTheirPins(t *testing.T) {
	for _, id := range Pinned() {
		if _, err := Vectors(id); err != nil {
			t.Error(err)
		}
	}
}

func TestVectorFilesArePinned(t *testing.T) {
	pinned := map[string]bool{}
	for _, id := range Pinned() {
		pinned[Name(id)] = true
	}
	names, err := Files()
	if err != nil {
		t.Fatal(err)
	}
	if len(names) == 0 {
		t.Fatal("no semantic vector files embedded")
	}
	for _, name := range names {
		if !pinned[name] {
			t.Errorf("%s has no pinned contract revision", name)
		}
	}
}

func TestVectorsRefuseUnpinnedAndEdited(t *testing.T) {
	if _, err := Vectors(contract.ID{Component: "observation", Revision: 1}); err == nil || !strings.Contains(err.Error(), "no semantic vectors") {
		t.Fatalf("observation/1 vectors: %v", err)
	}
	saved := files
	t.Cleanup(func() { files = saved })
	files = fstest.MapFS{"pack-1.json": {Data: []byte("{}\n")}}
	if _, err := Vectors(packV1); err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("edited pack/1 vectors: %v", err)
	}
	if _, err := Vectors(comparatorV1); err == nil || !strings.Contains(err.Error(), "file does not exist") {
		t.Fatalf("missing comparator/1 vectors: %v", err)
	}
	files = fstest.MapFS{"pack-1.json": {Data: []byte("{}\n")}, "pack-2.json": {Data: []byte("{}\n")}}
	if names, err := Files(); err != nil || len(names) != 2 {
		t.Fatalf("Files: %v, %v", names, err)
	}
}
