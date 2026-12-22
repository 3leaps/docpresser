// Package model defines the governed data structures for docpresser packs,
// observations, run manifests, and verification reports. Each artifact
// records the contract it is written under (see schemas/docpresser).
package model

import "github.com/3leaps/docpresser/schemas/docpresser/contract"

const (
	// Generator identifies the deterministic SplitMix64 workload generator.
	Generator = "splitmix64-docpresser/v1"
	// StructcorpusPinnedCommit is the default pinned 3leaps/structcorpus commit for Wave 1.
	StructcorpusPinnedCommit = "b52fcd090d6879a0bd58ec5a5496c6a4de90504e"
)

// Pack represents pack.json in a bound corpus or generated synthetic pack.
type Pack struct {
	Contract        contract.Ref `json:"contract"`
	Comparator      contract.Ref `json:"comparator"`
	State           string       `json:"state"`
	PackKind        string       `json:"pack_kind"`
	FormatFamily    string       `json:"format_family"`
	Tier            string       `json:"tier"`
	Scenario        string       `json:"scenario,omitempty"`
	Generator       string       `json:"generator,omitempty"`
	Seed            string       `json:"seed,omitempty"`
	Scale           string       `json:"scale,omitempty"`
	CorpusCommit    string       `json:"corpus_commit,omitempty"`
	CorpusProfile   string       `json:"corpus_profile,omitempty"`
	CaseCount       int          `json:"case_count"`
	TotalInputBytes int64        `json:"total_input_bytes"`
	Files           []PackFile   `json:"files"`
}

// PackFile inventories a file inside a pack directory.
type PackFile struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Bytes   int64  `json:"bytes"`
	Records int    `json:"records"`
}

// PackCase represents one line in cases.ndjson inside a pack directory.
type PackCase struct {
	CaseID      string          `json:"case_id"`
	Format      string          `json:"format"`
	Axis        string          `json:"axis"`
	Profile     string          `json:"profile"`
	Operation   string          `json:"operation"`
	InputPath   string          `json:"input_path"`
	InputSHA256 string          `json:"input_sha256"`
	InputBytes  int64           `json:"input_bytes"`
	Expected    CaseExpectation `json:"expected"`
	Budgets     *CaseBudgets    `json:"budgets,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	Description string          `json:"description,omitempty"`
}

// CaseExpectation defines the expected oracle outcome for a PackCase.
type CaseExpectation struct {
	Outcome               string   `json:"outcome"`
	OutputSHA256          string   `json:"output_sha256,omitempty"`
	CanonicalValue        string   `json:"canonical_value,omitempty"`
	ErrorPhase            string   `json:"error_phase,omitempty"`
	ErrorCode             string   `json:"error_code,omitempty"`
	YAML12CanonicalSHA256 string   `json:"yaml12_canonical_sha256,omitempty"`
	YAML11DivergentSHA256 string   `json:"yaml11_divergent_sha256,omitempty"`
	RequireNoDivergence   bool     `json:"require_no_divergence,omitempty"`
	MigrationCategory     string   `json:"migration_category,omitempty"`
	ExpectedHazards       []string `json:"expected_hazards,omitempty"`
}

// CaseBudgets defines per-case resource containment thresholds.
type CaseBudgets struct {
	MaxWallMs             int64   `json:"max_wall_ms,omitempty"`
	MaxRSSBytes           int64   `json:"max_rss_bytes,omitempty"`
	MaxOutputBytes        int64   `json:"max_output_bytes,omitempty"`
	MaxAmplificationRatio float64 `json:"max_amplification_ratio,omitempty"`
}

// Observation represents a single line in observations.ndjson.
type Observation struct {
	CaseID         string   `json:"case_id"`
	Subject        string   `json:"subject"`
	Role           string   `json:"role,omitempty"`
	Operation      string   `json:"operation"`
	InputSHA256    string   `json:"input_sha256"`
	InputBytes     int64    `json:"input_bytes"`
	Status         string   `json:"status"`
	OutputSHA256   string   `json:"output_sha256,omitempty"`
	OutputBytes    *int64   `json:"output_bytes"` // nil: not measured
	DocumentCount  int      `json:"document_count,omitempty"`
	EventCount     int      `json:"event_count,omitempty"`
	CanonicalValue string   `json:"canonical_value,omitempty"`
	ErrorPhase     string   `json:"error_phase,omitempty"`
	ErrorCode      string   `json:"error_code,omitempty"`
	Signal         string   `json:"signal,omitempty"`
	DurationNs     int64    `json:"duration_ns"`
	ParseNs        int64    `json:"parse_ns,omitempty"`
	EmitNs         int64    `json:"emit_ns,omitempty"`
	PeakRSSBytes   *int64   `json:"peak_rss_bytes"` // nil: not measured
	ExitCode       int      `json:"exit_code"`
	HazardsFound   []string `json:"hazards_found,omitempty"`
}

// RunManifest represents run-manifest.json in an evidence bundle directory.
type RunManifest struct {
	Contract          contract.Ref      `json:"contract"`
	DocpresserVersion string            `json:"docpresser_version"`
	State             string            `json:"state"`
	RunID             string            `json:"run_id"`
	Profile           string            `json:"profile"`
	Pack              BoundInput        `json:"pack"`
	Observations      ObservationSet    `json:"observations"`
	DriverProtocol    string            `json:"driver_protocol"`
	StartedAt         string            `json:"started_at"`
	CompletedAt       string            `json:"completed_at"`
	Host              HostMetadata      `json:"host"`
	Subjects          []SubjectMetadata `json:"subjects"`
}

// BoundInput binds an input artifact by content digest and the contract it
// was read under.
type BoundInput struct {
	SHA256   string       `json:"sha256"`
	Contract contract.Ref `json:"contract"`
}

// ObservationSet binds observations.ndjson by digest, record count and the
// contract of its records.
type ObservationSet struct {
	SHA256   string       `json:"sha256"`
	Count    int          `json:"count"`
	Contract contract.Ref `json:"contract"`
}

// HostMetadata records the platform and Go runtime executing the coordinator.
type HostMetadata struct {
	GOOS              string `json:"goos"`
	GOARCH            string `json:"goarch"`
	GoVersion         string `json:"go_version"`
	NumCPU            int    `json:"num_cpu"`
	CoordinatorSHA256 string `json:"coordinator_sha256"`
}

// SubjectMetadata describes a subject driver invoked during a run.
type SubjectMetadata struct {
	Name           string   `json:"name"`
	Role           string   `json:"role"`
	DriverSubject  string   `json:"driver_subject"`
	SubjectVersion string   `json:"subject_version"`
	Language       string   `json:"language"`
	Engine         string   `json:"engine"`
	Formats        []string `json:"formats"`
	Operations     []string `json:"operations"`
	DriverSHA256   string   `json:"driver_sha256"`
	DriverProtocol string   `json:"driver_protocol"`
}

// VerificationReport represents the structured output of the offline oracle.
type VerificationReport struct {
	Contract            contract.Ref       `json:"contract"`
	RunID               string             `json:"run_id"`
	Profile             string             `json:"profile"`
	Inputs              ReportInputs       `json:"inputs"`
	Comparator          *contract.Ref      `json:"comparator,omitempty"`
	Verifier            Verifier           `json:"verifier"`
	Verdict             string             `json:"verdict"`
	Correctness         CorrectnessSummary `json:"correctness"`
	Containment         ContainmentSummary `json:"containment"`
	MigrationDivergence MigrationSummary   `json:"migration_divergence"`
	Telemetry           []SubjectTelemetry `json:"telemetry"`
	Findings            []Finding          `json:"findings"`
}

// ReportInputs records each verified input as it was read.
type ReportInputs struct {
	Pack         ReportInput `json:"pack"`
	RunManifest  ReportInput `json:"run_manifest"`
	Observations ReportInput `json:"observations"`
}

// ReportInput records an input's content digest and contract, each only when
// the verifier could read it.
type ReportInput struct {
	SHA256   string        `json:"sha256,omitempty"`
	Contract *contract.Ref `json:"contract,omitempty"`
}

// Verifier identifies the build that produced a report.
type Verifier struct {
	DocpresserVersion string `json:"docpresser_version"`
	CoordinatorSHA256 string `json:"coordinator_sha256"`
}

// CorrectnessSummary summarizes Axis 1 (Specification & Canonical Correctness).
type CorrectnessSummary struct {
	Verdict      string `json:"verdict"`
	Passed       int    `json:"passed"`
	Failed       int    `json:"failed"`
	Unsupported  int    `json:"unsupported"`
	Inconclusive int    `json:"inconclusive"`
}

// ContainmentSummary summarizes Axis 2 (Resource Containment & Failure Mode).
type ContainmentSummary struct {
	Verdict               string `json:"verdict"`
	RefusedBounded        int    `json:"refused_bounded"`
	OOMKilled             int    `json:"oom_killed"`
	CrashSignal           int    `json:"crash_signal"`
	ProtocolError         int    `json:"protocol_error"`
	TimeoutExceeded       int    `json:"timeout_exceeded"`
	AmplificationExceeded int    `json:"amplification_exceeded"`
	WithinBudget          int    `json:"within_budget"`
	BudgetUnmeasured      int    `json:"budget_unmeasured"`
}

// MigrationSummary summarizes Axis 3 (Cross-Edition Migration Divergence).
type MigrationSummary struct {
	TotalFindings int                `json:"total_findings"`
	ByCategory    map[string]int     `json:"by_category"`
	Findings      []MigrationFinding `json:"findings"`
}

// MigrationFinding records how a subject handled a YAML 1.1 vs 1.2 construct.
type MigrationFinding struct {
	CaseID          string `json:"case_id"`
	Category        string `json:"category"`
	TargetSubject   string `json:"target_subject"`
	BaselineSubject string `json:"baseline_subject"`
	Summary         string `json:"summary"`
}

// SubjectTelemetry summarizes Axis 4 (Comparative Telemetry) for one subject.
type SubjectTelemetry struct {
	Subject               string   `json:"subject"`
	Role                  string   `json:"role"`
	Cases                 int      `json:"cases"`
	TotalInputBytes       int64    `json:"total_input_bytes"`
	TotalDurationNs       int64    `json:"total_duration_ns"`
	ThroughputMiBPerS     float64  `json:"throughput_mib_per_s"`
	DocsPerS              float64  `json:"docs_per_s"`
	P50Ns                 int64    `json:"p50_ns"`
	P95Ns                 int64    `json:"p95_ns"`
	P99Ns                 int64    `json:"p99_ns"`
	PeakRSSBytes          *int64   `json:"peak_rss_bytes"`          // nil: no observation measured it
	MaxAmplificationRatio *float64 `json:"max_amplification_ratio"` // nil: no observation measured output exactly
	// MaxAmplificationRatioLowerBound is the largest ratio among observations
	// whose output size is known only as a lower bound; nil when there were none.
	MaxAmplificationRatioLowerBound *float64 `json:"max_amplification_ratio_lower_bound"`
}

// Finding represents a specific verification failure or discrepancy.
type Finding struct {
	Axis    string `json:"axis"`
	CaseID  string `json:"case_id,omitempty"`
	Subject string `json:"subject,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}
