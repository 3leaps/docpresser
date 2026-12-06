package oracle

import (
	"encoding/json"
	"testing"

	"github.com/3leaps/docpresser/internal/model"
	"github.com/3leaps/docpresser/internal/semvec"
	contracts "github.com/3leaps/docpresser/schemas/docpresser"
	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

func lookup(t *testing.T, id contract.ID) *contract.Contract {
	t.Helper()
	reg, err := contracts.Registry()
	if err != nil {
		t.Fatal(err)
	}
	c, err := reg.Lookup(id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The oracle reads cases.ndjson with its own reader. It must yield what the
// pack/1 vectors record, which the pack reader is held to as well.
func TestPackV1SemanticVectorsOracleReader(t *testing.T) {
	if semvec.Bootstrapping() {
		t.Skip("pack/1 vectors are recorded by the pack reader")
	}
	packC := lookup(t, contracts.PackV1)
	var file struct {
		Contract string `json:"contract"`
		About    string `json:"about"`
		Vectors  []struct {
			Name   string          `json:"name"`
			NDJSON string          `json:"ndjson"`
			Want   json.RawMessage `json:"want"`
		} `json:"vectors"`
	}
	semvec.Load(t, contracts.PackV1, &file)
	if len(file.Vectors) == 0 {
		t.Fatal("no pack/1 vectors")
	}
	for _, v := range file.Vectors {
		var got struct {
			Cases   any  `json:"cases,omitempty"`
			Refused bool `json:"refused,omitempty"`
		}
		if cases, err := parseCases(packC, []byte(v.NDJSON)); err != nil {
			got.Refused = true
		} else {
			got.Cases = cases
		}
		ok, gotJSON, err := semvec.Equal(got, v.Want)
		if err != nil {
			t.Fatalf("%s: %v", v.Name, err)
		}
		if !ok {
			t.Errorf("%s:\n got  %s\n want %s", v.Name, gotJSON, v.Want)
		}
	}
}

// comparatorVectors is the vector file of comparator/1: cases, subjects and
// observations, and the report sections the comparison rules produce.
type comparatorVectors struct {
	Contract string             `json:"contract"`
	About    string             `json:"about"`
	Vectors  []comparatorVector `json:"vectors"`
}

type comparatorVector struct {
	Name         string              `json:"name"`
	Cases        []json.RawMessage   `json:"cases"`
	Subjects     []comparatorSubject `json:"subjects"`
	Observations []json.RawMessage   `json:"observations"`
	Want         json.RawMessage     `json:"want"`
}

type comparatorSubject struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

type comparatorFinding struct {
	Axis    string `json:"axis"`
	CaseID  string `json:"case_id"`
	Subject string `json:"subject"`
	Code    string `json:"code"`
}

// comparatorOutcome is the part of a report the comparison rules decide.
// Finding messages and telemetry are not part of it.
type comparatorOutcome struct {
	Verdict             string                   `json:"verdict"`
	Correctness         model.CorrectnessSummary `json:"correctness"`
	Containment         model.ContainmentSummary `json:"containment"`
	MigrationDivergence model.MigrationSummary   `json:"migration_divergence"`
	Findings            []comparatorFinding      `json:"findings"`
}

func TestComparatorV1SemanticVectors(t *testing.T) {
	packC := lookup(t, contracts.PackV1)
	obsC := lookup(t, contracts.ObservationV1)
	var file comparatorVectors
	semvec.Load(t, contracts.ComparatorV1, &file)
	if file.Contract != contracts.ComparatorV1.String() {
		t.Fatalf("vector file names contract %q", file.Contract)
	}
	seen := map[string]bool{}
	for i := range file.Vectors {
		v := &file.Vectors[i]
		if v.Name == "" || seen[v.Name] {
			t.Fatalf("vector %d: name %q is empty or repeated", i, v.Name)
		}
		seen[v.Name] = true

		// Inputs are read under their contracts, as Verify reads them.
		cases := make([]model.PackCase, len(v.Cases))
		for j, raw := range v.Cases {
			if err := packC.Decode("case.schema.json", raw, &cases[j]); err != nil {
				t.Fatalf("%s: case %d: %v", v.Name, j, err)
			}
		}
		observations := make([]model.Observation, len(v.Observations))
		for j, raw := range v.Observations {
			if err := obsC.Decode("observation.schema.json", raw, &observations[j]); err != nil {
				t.Fatalf("%s: observation %d: %v", v.Name, j, err)
			}
		}
		var manifest model.RunManifest
		for _, s := range v.Subjects {
			manifest.Subjects = append(manifest.Subjects, model.SubjectMetadata{Name: s.Name, Role: s.Role})
		}

		report, addFinding := newReport(contract.Ref{}, model.Verifier{})
		evaluateObservations(cases, manifest, observations, report, addFinding)
		got := comparatorOutcome{
			Verdict:             report.Verdict,
			Correctness:         report.Correctness,
			Containment:         report.Containment,
			MigrationDivergence: report.MigrationDivergence,
			Findings:            make([]comparatorFinding, 0, len(report.Findings)),
		}
		for _, f := range report.Findings {
			got.Findings = append(got.Findings, comparatorFinding{Axis: f.Axis, CaseID: f.CaseID, Subject: f.Subject, Code: f.Code})
		}

		if semvec.Bootstrapping() {
			raw, err := semvec.Marshal(got, "")
			if err != nil {
				t.Fatal(err)
			}
			v.Want = raw
			continue
		}
		ok, gotJSON, err := semvec.Equal(got, v.Want)
		if err != nil {
			t.Fatalf("%s: %v", v.Name, err)
		}
		if !ok {
			t.Errorf("%s:\n got  %s\n want %s", v.Name, gotJSON, v.Want)
		}
	}
	if semvec.Bootstrapping() {
		semvec.Write(t, contracts.ComparatorV1, file)
	}
}
