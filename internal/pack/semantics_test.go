package pack

import (
	"encoding/json"
	"testing"

	"github.com/3leaps/docpresser/internal/semvec"
	contracts "github.com/3leaps/docpresser/schemas/docpresser"
)

// packVectors is the vector file of pack/1: case records and what reading
// them yields. The oracle replays the same vectors through its own reader.
type packVectors struct {
	Contract string       `json:"contract"`
	About    string       `json:"about"`
	Vectors  []packVector `json:"vectors"`
}

type packVector struct {
	Name   string          `json:"name"`
	NDJSON string          `json:"ndjson"`
	Want   json.RawMessage `json:"want"`
}

// packOutcome is what reading one cases.ndjson yields: the decoded cases, or
// a refusal.
type packOutcome struct {
	Cases   any  `json:"cases,omitempty"`
	Refused bool `json:"refused,omitempty"`
}

func TestPackV1SemanticVectors(t *testing.T) {
	packC, _, err := packContracts()
	if err != nil {
		t.Fatal(err)
	}
	var file packVectors
	semvec.Load(t, contracts.PackV1, &file)
	if file.Contract != contracts.PackV1.String() {
		t.Fatalf("vector file names contract %q", file.Contract)
	}
	seen := map[string]bool{}
	for i := range file.Vectors {
		v := &file.Vectors[i]
		if v.Name == "" || seen[v.Name] {
			t.Fatalf("vector %d: name %q is empty or repeated", i, v.Name)
		}
		seen[v.Name] = true
		var got packOutcome
		if cases, err := ParseCasesNDJSON(packC, []byte(v.NDJSON)); err != nil {
			got.Refused = true
		} else {
			got.Cases = cases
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
		semvec.Write(t, contracts.PackV1, file)
	}
}
