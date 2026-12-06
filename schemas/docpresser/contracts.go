// Package docpresser holds the registry of supported docpresser artifact
// contracts and their embedded schema assets.
package docpresser

import (
	"embed"
	"sync"

	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

//go:embed pack
var assets embed.FS

// Supported contract revisions.
var (
	PackV1       = contract.ID{Component: "pack", Revision: 1}
	ComparatorV1 = contract.ID{Component: "comparator", Revision: 1}
)

// Pinned contract digests. Working revisions: the digests change until the
// release that first ships them, and never after.
const (
	packV1SHA256       = "ea091000885c7bcb7fd7c10a6d099ec049eb4a136924b884719c1131fb8740db"
	comparatorV1SHA256 = "c6503c5ed32b1531c9c29d1182a3b8580188ea3c320cfddc941b83e221723a51"
)

func entries() []contract.Entry {
	return []contract.Entry{
		{ID: PackV1, SHA256: packV1SHA256, Assets: assets, Dir: "pack/1", Roots: []string{"pack.schema.json", "case.schema.json"}},
		{ID: ComparatorV1, SHA256: comparatorV1SHA256},
	}
}

var registry = sync.OnceValues(func() (*contract.Registry, error) {
	return contract.NewRegistry(entries()...)
})

// Registry returns the registry of supported contracts. It fails if any
// embedded asset no longer matches its pinned digest or the closed schema
// subset.
func Registry() (*contract.Registry, error) {
	return registry()
}
