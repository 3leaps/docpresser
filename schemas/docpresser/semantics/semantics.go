// Package semantics holds the semantic vectors of the contract revisions whose
// behavior is encoded in Go rather than in schema assets: case reading for
// pack, the comparison rules for comparator. Each such revision has one vector
// file, <component>-<revision>.json, whose digest is pinned here. A change
// that alters a vector needs a new revision. Like the contract digests, a
// working revision's vectors change until the release that first ships it,
// and never after. Unlike schema assets, the vectors are not part of the
// contract digest: an artifact records the revision only, so a vector change
// under an unchanged revision is not visible to readers. That rule is held by
// review of the pin, not enforced mechanically.
//
// Only tests import this package, so the vectors are not built into
// docpresser.
package semantics

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"sort"

	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

//go:embed *.json
var embedded embed.FS

// files is replaced only by tests.
var files fs.FS = embedded

var pins = map[contract.ID]string{
	{Component: "pack", Revision: 1}:       "27e977dbaf4ed0195cec20dffb6062f018b9e6006b93378832f4c6ee47fe79d1",
	{Component: "comparator", Revision: 1}: "f5ee50ae62f7dab68fd17262ed740de25b519c23190e1577fc5c762bc454828c",
}

// Components are the components whose revisions carry Go behavior. The
// implementation has one behavior per component, so the registry may hold
// only one revision of each.
var Components = []string{"pack", "comparator"}

// Pinned returns the contract revisions that have vectors, in id order.
func Pinned() []contract.ID {
	ids := make([]contract.ID, 0, len(pins))
	for id := range pins {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	return ids
}

// Name returns the file name of a revision's vectors.
func Name(id contract.ID) string {
	return fmt.Sprintf("%s-%d.json", id.Component, id.Revision)
}

// Files lists the embedded vector files.
func Files() ([]string, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, nil
}

// Vectors returns the vector file of a contract revision that carries Go
// behavior. It fails if the revision has no vectors or the embedded file no
// longer matches its pinned digest.
func Vectors(id contract.ID) ([]byte, error) {
	pin, ok := pins[id]
	if !ok {
		return nil, fmt.Errorf("contract %s has no semantic vectors", id)
	}
	data, err := fs.ReadFile(files, Name(id))
	if err != nil {
		return nil, fmt.Errorf("contract %s semantic vectors: %w", id, err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != pin {
		return nil, fmt.Errorf("contract %s semantic vectors %s: sha256 %s, pinned %s", id, Name(id), got, pin)
	}
	return data, nil
}
