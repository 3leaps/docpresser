package pack

import (
	"encoding/json"
	"testing"

	"github.com/3leaps/docpresser/internal/semvec"
	contracts "github.com/3leaps/docpresser/schemas/docpresser"
)

// packVector is one pack/1 vector: a cases.ndjson body (with Fill bytes in
// place of its placeholder) and what reading it yields. The oracle replays
// the same vectors through its own reader.
type packVector struct {
	Name     string          `json:"name"`
	NDJSON   string          `json:"ndjson"`
	BytesHex string          `json:"bytes_hex,omitempty"`
	Fill     int             `json:"fill,omitempty"`
	Want     json.RawMessage `json:"want"`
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
	seen := map[string]bool{}
	for _, set := range semvec.LoadSets[packVector](t, contracts.PackV1) {
		file := set.File
		for i := range file.Vectors {
			v := &file.Vectors[i]
			if v.Name == "" || seen[v.Name] {
				t.Fatalf("vector %d: name %q is empty or repeated", i, v.Name)
			}
			seen[v.Name] = true
			body, err := semvec.Body(v.NDJSON, v.BytesHex, v.Fill)
			if err != nil {
				t.Fatalf("%s: %v", v.Name, err)
			}
			var got packOutcome
			if cases, err := ParseCasesNDJSON(packC, body); err != nil {
				got.Refused = true
			} else {
				got.Cases = cases
			}
			if semvec.Bootstrapping() {
				raw, err := semvec.Outcome(got, v.Fill)
				if err != nil {
					t.Fatal(err)
				}
				v.Want = raw
				continue
			}
			ok, gotJSON, err := semvec.Equal(got, v.Want, v.Fill)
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
