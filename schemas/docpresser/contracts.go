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
	comparatorV1SHA256         = "87555a5aa1377444333ec2242e11646722cc6d32001b4aadb1346a69f4cb5e3c"
	observationV1SHA256        = "71f4719ca60f862804e1ee2fb6d0252d7ef4ac69ab47483b1b097748aaeabae3"
	runManifestV1SHA256        = "240913106cca31fdd3187331a41f5cff811599499adf30d775c4f8253504a0b1"
	verificationReportV1SHA256 = "a039b9d18c2cca9e61ea8cc5be001d4476c3739c100be0a4eddfebf5ea42d4b6"
)

// Digests of the normative semantic vectors (schemas/docpresser/semantics)
// of the revisions whose behavior is encoded in Go. Each is bound into its
// contract digest, so the normative vectors are frozen with the revision.
const (
	packV1VectorsSHA256       = "ede042acec4c36dacbd065ab8ae78d6f51dc180903d21a00f19689fb6edf157e"
	comparatorV1VectorsSHA256 = "1fdc88873780ccbadedcd65a8704fb06ae2497bc01e6280172717ed23fecffe4"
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
