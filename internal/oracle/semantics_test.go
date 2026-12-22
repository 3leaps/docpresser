package oracle

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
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
	for _, set := range semvec.LoadSets[struct {
		Name     string          `json:"name"`
		NDJSON   string          `json:"ndjson"`
		BytesHex string          `json:"bytes_hex,omitempty"`
		Fill     int             `json:"fill,omitempty"`
		Want     json.RawMessage `json:"want"`
	}](t, contracts.PackV1) {
		file := set.File
		for _, v := range file.Vectors {
			var got struct {
				Cases   any  `json:"cases,omitempty"`
				Refused bool `json:"refused,omitempty"`
			}
			body, err := semvec.Body(v.NDJSON, v.BytesHex, v.Fill)
			if err != nil {
				t.Fatalf("%s: %v", v.Name, err)
			}
			if cases, err := parseCases(packC, body); err != nil {
				got.Refused = true
			} else {
				got.Cases = cases
			}
			ok, gotJSON, err := semvec.Equal(got, v.Want, v.Fill)
			if err != nil {
				t.Fatalf("%s: %v", v.Name, err)
			}
			if !ok {
				t.Errorf("%s:\n got  %s\n want %s", v.Name, gotJSON, v.Want)
			}
		}
	}
}

// comparatorVector is one comparator/1 vector: cases, subjects and
// observations, and the report sections the comparison rules produce.
type comparatorVector struct {
	Name         string              `json:"name"`
	Cases        []json.RawMessage   `json:"cases"`
	Subjects     []comparatorSubject `json:"subjects"`
	Observations []json.RawMessage   `json:"observations"`
	Copies       int                 `json:"copies,omitempty"`
	Summary      bool                `json:"summary,omitempty"`
	Want         json.RawMessage     `json:"want"`
}

// replicate expands a vector with copies: each subject s becomes s#0 ..
// s#(copies-1), and each observation of s is repeated once per copy under the
// copy's name. It lets a vector hold hundreds of identical outcomes without
// writing them out.
func replicate(subjects []comparatorSubject, observations []model.Observation, copies int) ([]comparatorSubject, []model.Observation, error) {
	if copies == 0 {
		return subjects, observations, nil
	}
	if copies < 2 {
		return nil, nil, fmt.Errorf("copies %d: must be 0 or at least 2", copies)
	}
	var outS []comparatorSubject
	for _, s := range subjects {
		for i := range copies {
			outS = append(outS, comparatorSubject{Name: s.Name + "#" + strconv.Itoa(i), Role: s.Role})
		}
	}
	var outO []model.Observation
	for _, o := range observations {
		for i := range copies {
			c := o
			c.Subject = o.Subject + "#" + strconv.Itoa(i)
			outO = append(outO, c)
		}
	}
	return outS, outO, nil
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
	FindingCounts       []findingCount           `json:"finding_counts,omitempty"`
}

// findingCount is the number of findings with one axis and code, in order
// of first appearance. A summary vector compares these instead of listing
// every finding.
type findingCount struct {
	Axis  string `json:"axis"`
	Code  string `json:"code"`
	Count int    `json:"count"`
}

func countFindings(fs []comparatorFinding) []findingCount {
	var out []findingCount
	index := map[[2]string]int{}
	for _, f := range fs {
		k := [2]string{f.Axis, f.Code}
		i, ok := index[k]
		if !ok {
			i = len(out)
			index[k] = i
			out = append(out, findingCount{Axis: f.Axis, Code: f.Code})
		}
		out[i].Count++
	}
	return out
}

func TestComparatorV1SemanticVectors(t *testing.T) {
	packC := lookup(t, contracts.PackV1)
	obsC := lookup(t, contracts.ObservationV1)
	seen := map[string]bool{}
	for _, set := range semvec.LoadSets[comparatorVector](t, contracts.ComparatorV1) {
		file := set.File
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
			subjects, observations, err := replicate(v.Subjects, observations, v.Copies)
			if err != nil {
				t.Fatalf("%s: %v", v.Name, err)
			}
			var manifest model.RunManifest
			for _, s := range subjects {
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
			if v.Summary {
				got.FindingCounts = countFindings(got.Findings)
				got.Findings = []comparatorFinding{}
			}

			if semvec.Bootstrapping() {
				raw, err := semvec.Outcome(got, 0)
				if err != nil {
					t.Fatal(err)
				}
				v.Want = raw
				continue
			}
			ok, gotJSON, err := semvec.Equal(got, v.Want, 0)
			if err != nil {
				t.Fatalf("%s: %v", v.Name, err)
			}
			if !ok {
				t.Errorf("%s:\n got  %s\n want %s", v.Name, gotJSON, v.Want)
			}
		}
		if semvec.Bootstrapping() {
			semvec.Write(t, set)
		}
	}
}

func TestReplicate(t *testing.T) {
	subs := []comparatorSubject{{Name: "a", Role: "target"}, {Name: "b", Role: "baseline"}}
	obs := []model.Observation{{Subject: "a", CaseID: "c"}, {Subject: "x", CaseID: "c"}}
	gotS, gotO, err := replicate(subs, obs, 3)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range gotS {
		names = append(names, s.Name+"/"+s.Role)
	}
	if want := "a#0/target a#1/target a#2/target b#0/baseline b#1/baseline b#2/baseline"; strings.Join(names, " ") != want {
		t.Fatalf("subjects %v", names)
	}
	var on []string
	for _, o := range gotO {
		on = append(on, o.Subject+"/"+o.CaseID)
	}
	if want := "a#0/c a#1/c a#2/c x#0/c x#1/c x#2/c"; strings.Join(on, " ") != want {
		t.Fatalf("observations %v", on)
	}
	if s, o, err := replicate(subs, obs, 0); err != nil || len(s) != 2 || len(o) != 2 {
		t.Fatalf("copies 0: %v %v %v", s, o, err)
	}
	for _, n := range []int{1, -1} {
		if _, _, err := replicate(subs, obs, n); err == nil {
			t.Errorf("copies %d accepted", n)
		}
	}
}

func TestCountFindings(t *testing.T) {
	got := countFindings([]comparatorFinding{
		{Axis: "x", Code: "b"}, {Axis: "x", Code: "a"}, {Axis: "x", Code: "b"}, {Axis: "y", Code: "b"},
	})
	want := []findingCount{{"x", "b", 2}, {"x", "a", 1}, {"y", "b", 1}}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
	if countFindings(nil) != nil {
		t.Fatal("no findings must give no counts")
	}
}
