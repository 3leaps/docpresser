// Package docpresser holds the registry of supported docpresser artifact
// contracts and their embedded schema assets.
package docpresser

import (
	"embed"
	"sync"

	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

//go:embed pack observation run-manifest verification-report
var assets embed.FS

// Supported contract revisions.
var (
	PackV1               = contract.ID{Component: "pack", Revision: 1}
	ComparatorV1         = contract.ID{Component: "comparator", Revision: 1}
	ObservationV1        = contract.ID{Component: "observation", Revision: 1}
	RunManifestV1        = contract.ID{Component: "run-manifest", Revision: 1}
	VerificationReportV1 = contract.ID{Component: "verification-report", Revision: 1}
)

// Pinned contract digests. Working revisions: the digests change until the
// release that first ships them, and never after.
const (
	packV1SHA256               = "c72d604146a61e68dd0522c12cfeec7541258d44fce95644de008a1488023cf5"
	comparatorV1SHA256         = "a86fd7ef1c86ed880e80c5ed193e5707325ea372ab3e0d615d6c8be2067202bf"
	observationV1SHA256        = "55543c37af100b069840c2130fc30a29b08f604bf628710feba65a484a607d05"
	runManifestV1SHA256        = "240913106cca31fdd3187331a41f5cff811599499adf30d775c4f8253504a0b1"
	verificationReportV1SHA256 = "b5c8adc9b9be2c6c5e81bc2e0cde6dbeabca7820cb478029921df862819b2395"
)

// Digests of the normative semantic vectors (schemas/docpresser/semantics)
// of the revisions whose behavior is encoded in Go. Each is bound into its
// contract digest, so the normative vectors are frozen with the revision.
const (
	packV1VectorsSHA256       = "ede042acec4c36dacbd065ab8ae78d6f51dc180903d21a00f19689fb6edf157e"
	comparatorV1VectorsSHA256 = "43323398fea475da3aaf792230f3675d81b407fd7dfe1bfd81bade47f85f7b8a"
)

func entries() []contract.Entry {
	return []contract.Entry{
		{ID: PackV1, SHA256: packV1SHA256, Assets: assets, Dir: "pack/1", Roots: []string{"pack.schema.json", "case.schema.json"},
			Reads: []contract.ID{ComparatorV1}, VectorsSHA256: packV1VectorsSHA256},
		{ID: ComparatorV1, SHA256: comparatorV1SHA256, VectorsSHA256: comparatorV1VectorsSHA256},
		{ID: ObservationV1, SHA256: observationV1SHA256, Assets: assets, Dir: "observation/1", Roots: []string{"observation.schema.json"}},
		{ID: RunManifestV1, SHA256: runManifestV1SHA256, Assets: assets, Dir: "run-manifest/1", Roots: []string{"run-manifest.schema.json"},
			Reads: []contract.ID{PackV1, ObservationV1}},
		{ID: VerificationReportV1, SHA256: verificationReportV1SHA256, Assets: assets, Dir: "verification-report/1", Roots: []string{"verification-report.schema.json"},
			Reads: []contract.ID{PackV1, ObservationV1, RunManifestV1, ComparatorV1}},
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
