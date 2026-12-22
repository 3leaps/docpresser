package docpresser

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"testing"

	"github.com/3leaps/docpresser/schemas/docpresser/contract"
	"github.com/3leaps/docpresser/schemas/docpresser/semantics"
)

// Each component with Go behavior is registered at exactly one revision,
// which binds the digest of its normative vector file into its contract
// digest; no other contract binds vectors.
func TestSemanticRevisionsBindTheirNormativeVectors(t *testing.T) {
	perComponent := map[string]int{}
	for _, e := range entries() {
		if !slices.Contains(semantics.Components, e.ID.Component) {
			if e.VectorsSHA256 != "" {
				t.Errorf("%s binds semantic vectors but %s is not a semantic component", e.ID, e.ID.Component)
			}
			continue
		}
		perComponent[e.ID.Component]++
		if e.VectorsSHA256 == "" {
			t.Errorf("%s carries Go behavior but binds no semantic vectors", e.ID)
			continue
		}
		data, err := semantics.Normative(e.ID)
		if err != nil {
			t.Error(err)
			continue
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != e.VectorsSHA256 {
			t.Errorf("%s normative vectors digest %s, entry binds %s", e.ID, got, e.VectorsSHA256)
		}
	}
	for _, c := range semantics.Components {
		if perComponent[c] != 1 {
			t.Errorf("component %s registered at %d revisions; the implementation has exactly one behavior", c, perComponent[c])
		}
	}
}

// The registry exposes the bound digest, and it is part of the contract
// digest.
func TestRegistryExposesTheBoundVectors(t *testing.T) {
	reg, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries() {
		c, err := reg.Lookup(e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c.VectorsSHA256() != e.VectorsSHA256 {
			t.Errorf("%s exposes vectors %q, entry binds %q", e.ID, c.VectorsSHA256(), e.VectorsSHA256)
		}
		if e.VectorsSHA256 == "" {
			continue
		}
		without, err := contract.DigestWithVectors(e.ID, c.Assets(), "")
		if err != nil {
			t.Fatal(err)
		}
		if without == c.SHA256() {
			t.Errorf("%s contract digest does not cover its vectors", e.ID)
		}
	}
}

// Every embedded vector file is the normative set of a registered semantic
// revision or a pinned supplementary set, and every supplementary set belongs
// to a registered semantic revision.
func TestEveryVectorFileIsAccountedFor(t *testing.T) {
	known := map[string]bool{}
	registered := map[contract.ID]bool{}
	for _, e := range entries() {
		registered[e.ID] = true
		if e.VectorsSHA256 != "" {
			known[semantics.NormativeName(e.ID)] = true
		}
	}
	for _, id := range semantics.SupplementedRevisions() {
		if !registered[id] || !slices.Contains(semantics.Components, id.Component) {
			t.Errorf("supplementary vectors pinned for %s, which is not a registered semantic revision", id)
		}
		known[semantics.SupplementaryName(id)] = true
	}
	names, err := semantics.Files()
	if err != nil {
		t.Fatal(err)
	}
	if len(names) == 0 {
		t.Fatal("no semantic vector files embedded")
	}
	for _, n := range names {
		if !known[n] {
			t.Errorf("%s is neither a bound normative set nor a pinned supplementary set", n)
		}
	}
}
