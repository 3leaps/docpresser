package docpresser

import (
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

func TestSemanticVectorsMatchTheirPins(t *testing.T) {
	for id := range semanticVectorPins() {
		if _, err := SemanticVectors(id); err != nil {
			t.Error(err)
		}
	}
}

func TestSemanticVectorFilesArePinned(t *testing.T) {
	pinned := map[string]bool{}
	for id := range semanticVectorPins() {
		pinned[semanticVectorsName(id)] = true
	}
	entries, err := fs.ReadDir(semantics, "semantics")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("no semantic vector files embedded")
	}
	for _, e := range entries {
		if name := "semantics/" + e.Name(); !pinned[name] {
			t.Errorf("%s has no pinned contract revision", name)
		}
	}
}

// Each component with Go behavior is registered at exactly one revision, and
// that revision has vectors; every pinned revision is registered.
func TestSemanticRevisionsAreRegisteredOnce(t *testing.T) {
	pins := semanticVectorPins()
	registered := map[contract.ID]bool{}
	perComponent := map[string]int{}
	for _, e := range entries() {
		registered[e.ID] = true
		if !slices.Contains(semanticComponents, e.ID.Component) {
			if _, ok := pins[e.ID]; ok {
				t.Errorf("%s has semantic vectors but %s is not a semantic component", e.ID, e.ID.Component)
			}
			continue
		}
		perComponent[e.ID.Component]++
		if _, ok := pins[e.ID]; !ok {
			t.Errorf("%s carries Go behavior but has no semantic vectors", e.ID)
		}
	}
	for _, c := range semanticComponents {
		if perComponent[c] != 1 {
			t.Errorf("component %s registered at %d revisions; the implementation has exactly one behavior", c, perComponent[c])
		}
	}
	for id := range pins {
		if !registered[id] {
			t.Errorf("semantic vectors pinned for unregistered contract %s", id)
		}
	}
}

func TestSemanticVectorsRefuseUnpinnedAndEdited(t *testing.T) {
	if _, err := SemanticVectors(ObservationV1); err == nil || !strings.Contains(err.Error(), "no semantic vectors") {
		t.Fatalf("observation/1 vectors: %v", err)
	}
	saved := semantics
	t.Cleanup(func() { semantics = saved })
	semantics = fstest.MapFS{"semantics/pack-1.json": {Data: []byte("{}\n")}}
	if _, err := SemanticVectors(PackV1); err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("edited pack/1 vectors: %v", err)
	}
	if _, err := SemanticVectors(ComparatorV1); err == nil || !strings.Contains(err.Error(), "file does not exist") {
		t.Fatalf("missing comparator/1 vectors: %v", err)
	}
}
