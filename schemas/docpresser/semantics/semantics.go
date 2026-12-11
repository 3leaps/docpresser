// Package semantics holds the semantic vectors of the contract revisions whose
// behavior is encoded in Go rather than in schema assets: case reading for
// pack, the comparison rules for comparator.
//
// Each such revision has one normative vector file, <component>-<revision>.json.
// Its digest is bound into the contract digest by the registry (Entry
// VectorsSHA256), so the normative vectors are frozen with the revision: a
// change to them is a change to the contract digest. A revision may also
// have a supplementary regression set,
// <component>-<revision>.supplementary.json, versioned independently and
// pinned here; it can grow after the revision ships without changing the
// contract digest.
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

	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

//go:embed *.json
var embedded embed.FS

// files is replaced only by tests.
var files fs.FS = embedded

// Components are the components whose revisions carry Go behavior. The
// implementation has one behavior per component, so the registry may hold
// only one revision of each.
var Components = []string{"pack", "comparator"}

// Supplement pins one version of a revision's supplementary vector set.
type Supplement struct {
	Version int
	SHA256  string
}

// supplements pins the supplementary sets; a revision without one is absent.
var supplements = map[contract.ID]Supplement{}

// NormativeName returns the file name of a revision's normative vectors.
func NormativeName(id contract.ID) string {
	return fmt.Sprintf("%s-%d.json", id.Component, id.Revision)
}

// SupplementaryName returns the file name of a revision's supplementary set.
func SupplementaryName(id contract.ID) string {
	return fmt.Sprintf("%s-%d.supplementary.json", id.Component, id.Revision)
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

// Normative returns a revision's normative vector file. Its digest is checked
// against the registry by the caller, which owns the binding.
func Normative(id contract.ID) ([]byte, error) {
	data, err := fs.ReadFile(files, NormativeName(id))
	if err != nil {
		return nil, fmt.Errorf("contract %s normative vectors: %w", id, err)
	}
	return data, nil
}

// Supplementary returns a revision's supplementary vector file and its pinned
// version, or ok false if the revision has none pinned. It fails if a pinned
// file is missing or no longer matches its pin.
func Supplementary(id contract.ID) (data []byte, version int, ok bool, err error) {
	pin, ok := supplements[id]
	if !ok {
		return nil, 0, false, nil
	}
	data, err = fs.ReadFile(files, SupplementaryName(id))
	if err != nil {
		return nil, 0, true, fmt.Errorf("contract %s supplementary vectors: %w", id, err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != pin.SHA256 {
		return nil, 0, true, fmt.Errorf("contract %s supplementary vectors %s: sha256 %s, pinned %s (version %d)", id, SupplementaryName(id), got, pin.SHA256, pin.Version)
	}
	return data, pin.Version, true, nil
}

// SupplementPinned reports the pinned supplementary set of a revision.
func SupplementPinned(id contract.ID) (Supplement, bool) {
	s, ok := supplements[id]
	return s, ok
}

// SupplementedRevisions lists the revisions with a pinned supplementary set.
func SupplementedRevisions() []contract.ID {
	ids := make([]contract.ID, 0, len(supplements))
	for id := range supplements {
		ids = append(ids, id)
	}
	return ids
}
