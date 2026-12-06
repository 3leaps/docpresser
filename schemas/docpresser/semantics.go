package docpresser

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"

	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

// Semantic vectors pin the behavior a contract revision encodes in Go rather
// than in its schema assets: case decoding for pack, the comparison rules for
// comparator. Each such revision has one vector file,
// semantics/<component>-<revision>.json, whose digest is pinned below. A
// change that alters a vector needs a new revision. Like the contract
// digests, a working revision's vectors change until the release that first
// ships it, and never after.
//
//go:embed semantics
var semanticsFS embed.FS

// semantics is replaced only by tests.
var semantics fs.FS = semanticsFS

const (
	packV1VectorsSHA256       = "39a3df5d82c202b33b095f482f8a32bb8fc644070f69a331cb546f5644656bb1"
	comparatorV1VectorsSHA256 = "baedd33be6113d9f73e4f422b02178850a706eef7374e6d20dfb39eb9ca0079a"
)

// semanticComponents are the components whose revisions carry Go behavior.
// The implementation has one behavior per component, so the registry may hold
// only one revision of each.
var semanticComponents = []string{"pack", "comparator"}

func semanticVectorPins() map[contract.ID]string {
	return map[contract.ID]string{
		PackV1:       packV1VectorsSHA256,
		ComparatorV1: comparatorV1VectorsSHA256,
	}
}

func semanticVectorsName(id contract.ID) string {
	return fmt.Sprintf("semantics/%s-%d.json", id.Component, id.Revision)
}

// SemanticVectors returns the vector file of a contract revision that carries
// Go behavior. It fails if the revision has no vectors or the embedded file
// no longer matches its pinned digest.
func SemanticVectors(id contract.ID) ([]byte, error) {
	pin, ok := semanticVectorPins()[id]
	if !ok {
		return nil, fmt.Errorf("contract %s has no semantic vectors", id)
	}
	name := semanticVectorsName(id)
	data, err := fs.ReadFile(semantics, name)
	if err != nil {
		return nil, fmt.Errorf("contract %s semantic vectors: %w", id, err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != pin {
		return nil, fmt.Errorf("contract %s semantic vectors %s: sha256 %s, pinned %s", id, name, got, pin)
	}
	return data, nil
}
