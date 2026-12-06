package docpresser

import (
	"slices"
	"testing"

	"github.com/3leaps/docpresser/schemas/docpresser/contract"
	"github.com/3leaps/docpresser/schemas/docpresser/semantics"
)

// Each component with Go behavior is registered at exactly one revision, and
// that revision has vectors; every revision with vectors is registered.
func TestSemanticRevisionsAreRegisteredOnce(t *testing.T) {
	pinned := map[contract.ID]bool{}
	for _, id := range semantics.Pinned() {
		pinned[id] = true
	}
	registered := map[contract.ID]bool{}
	perComponent := map[string]int{}
	for _, e := range entries() {
		registered[e.ID] = true
		if !slices.Contains(semantics.Components, e.ID.Component) {
			if pinned[e.ID] {
				t.Errorf("%s has semantic vectors but %s is not a semantic component", e.ID, e.ID.Component)
			}
			continue
		}
		perComponent[e.ID.Component]++
		if !pinned[e.ID] {
			t.Errorf("%s carries Go behavior but has no semantic vectors", e.ID)
		}
	}
	for _, c := range semantics.Components {
		if perComponent[c] != 1 {
			t.Errorf("component %s registered at %d revisions; the implementation has exactly one behavior", c, perComponent[c])
		}
	}
	for id := range pinned {
		if !registered[id] {
			t.Errorf("semantic vectors pinned for unregistered contract %s", id)
		}
	}
}
