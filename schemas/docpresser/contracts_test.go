package docpresser

import (
	"errors"
	"strings"
	"testing"

	"github.com/3leaps/docpresser/internal/model"
	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

const (
	hexA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hexB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func reg(t *testing.T) *contract.Registry {
	t.Helper()
	r, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func codeOf(err error) string {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

func packDoc(contractID, contractSHA, comparatorID, comparatorSHA string) string {
	return `{"contract":{"id":"` + contractID + `","sha256":"` + contractSHA + `"},` +
		`"comparator":{"id":"` + comparatorID + `","sha256":"` + comparatorSHA + `"},` +
		`"state":"complete","pack_kind":"synthetic","format_family":"yaml","tier":"smoke",` +
		`"case_count":1,"total_input_bytes":3,"files":[{"path":"cases.ndjson","sha256":"` + hexA + `","bytes":3,"records":1}]}`
}

func TestPackV1Decode(t *testing.T) {
	r := reg(t)
	doc := []byte(packDoc("docpresser.pack/1", packV1SHA256, "docpresser.comparator/1", comparatorV1SHA256))
	c, err := r.Open(doc, "pack")
	if err != nil {
		t.Fatal(err)
	}
	var meta struct {
		Contract        contract.Ref     `json:"contract"`
		Comparator      contract.Ref     `json:"comparator"`
		State           string           `json:"state"`
		PackKind        string           `json:"pack_kind"`
		FormatFamily    string           `json:"format_family"`
		Tier            string           `json:"tier"`
		CaseCount       int              `json:"case_count"`
		TotalInputBytes int64            `json:"total_input_bytes"`
		Files           []model.PackFile `json:"files"`
	}
	if err := c.Decode("pack.schema.json", doc, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Comparator.ID != "docpresser.comparator/1" || len(meta.Files) != 1 {
		t.Fatalf("decoded %+v", meta)
	}
}

func TestOpenChecksComponent(t *testing.T) {
	r := reg(t)
	// A comparator identity at the top of a document is not a pack.
	doc := []byte(`{"contract":{"id":"docpresser.comparator/1","sha256":"` + comparatorV1SHA256 + `"}}`)
	if _, err := r.Open(doc, "pack"); codeOf(err) != contract.CodeIncompatible {
		t.Fatalf("got %v", err)
	}
	for name, tc := range map[string]struct{ doc, code string }{
		"unknown revision": {packDoc("docpresser.pack/2", packV1SHA256, "docpresser.comparator/1", comparatorV1SHA256), contract.CodeUnsupported},
		"other digest":     {packDoc("docpresser.pack/1", hexB, "docpresser.comparator/1", comparatorV1SHA256), contract.CodeDigestMismatch},
		"legacy":           {`{"version":"docpresser/v0","schema_sha256":"` + hexA + `"}`, contract.CodeLegacyV0},
	} {
		if _, err := r.Open([]byte(tc.doc), "pack"); codeOf(err) != tc.code {
			t.Errorf("%s: got %v, want %s", name, err, tc.code)
		}
	}
}

func TestPackV1Schema(t *testing.T) {
	r := reg(t)
	c, err := r.Lookup(PackV1)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		doc  string
		want string
	}{
		"pack id other than pack/1":   {strings.Replace(packDoc("docpresser.pack/1", packV1SHA256, "docpresser.comparator/1", comparatorV1SHA256), `"docpresser.pack/1"`, `"docpresser.pack/7"`, 1), "pack.schema.json"},
		"comparator not a comparator": {packDoc("docpresser.pack/1", packV1SHA256, "docpresser.pack/1", comparatorV1SHA256), "pack.schema.json"},
		"legacy field":                {strings.Replace(packDoc("docpresser.pack/1", packV1SHA256, "docpresser.comparator/1", comparatorV1SHA256), `"state"`, `"schema_sha256":"`+hexA+`","state"`, 1), "pack.schema.json"},
	} {
		if err := c.Check("pack.schema.json", []byte(tc.doc)); err == nil || codeOf(err) != contract.CodeArtifactInvalid || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func caseLine(over map[string]string) string {
	f := map[string]string{
		"case_id": `"c1"`, "format": `"yaml"`, "axis": `"correctness"`, "profile": `"yaml-core"`,
		"operation": `"load_value"`, "input_path": `"inputs/a.yaml"`, "input_sha256": `"` + hexA + `"`,
		"input_bytes": `3`, "expected": `{"outcome":"accept"}`,
	}
	for k, v := range over {
		f[k] = v
	}
	parts := []string{}
	for _, k := range []string{"case_id", "format", "axis", "profile", "operation", "input_path", "input_sha256", "input_bytes", "expected", "budgets", "tags"} {
		if v, ok := f[k]; ok && v != "" {
			parts = append(parts, `"`+k+`":`+v)
		}
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func TestCaseV1Schema(t *testing.T) {
	r := reg(t)
	c, err := r.Lookup(PackV1)
	if err != nil {
		t.Fatal(err)
	}
	var good model.PackCase
	if err := c.Decode("case.schema.json", []byte(caseLine(map[string]string{"budgets": `{"max_wall_ms":5,"max_amplification_ratio":1.5}`, "tags": `["t"]`})), &good); err != nil {
		t.Fatal(err)
	}
	if good.Budgets == nil || good.Budgets.MaxWallMs != 5 {
		t.Fatalf("decoded %+v", good)
	}
	for name, over := range map[string]map[string]string{
		"blank case_id":     {"case_id": `"  "`},
		"unknown format":    {"format": `"toml"`},
		"unknown axis":      {"axis": `"speed"`},
		"unknown operation": {"operation": `"parse"`},
		"path outside":      {"input_path": `"other/a.yaml"`},
		"path parent":       {"input_path": `"inputs/../a"`},
		"path dot":          {"input_path": `"inputs/./a"`},
		"path double slash": {"input_path": `"inputs//a"`},
		"short digest":      {"input_sha256": `"abc"`},
		"upper digest":      {"input_sha256": `"` + strings.ToUpper(hexA) + `"`},
		"negative bytes":    {"input_bytes": `-1`},
		"missing bytes":     {"input_bytes": ""},
		"unknown outcome":   {"expected": `{"outcome":"maybe"}`},
		"zero budget":       {"budgets": `{"max_wall_ms":0}`},
		"zero ratio":        {"budgets": `{"max_amplification_ratio":0}`},
		"unknown budget":    {"budgets": `{"wall_ms":5}`},
		"case alias":        {"expected": `{"outcome":"accept","Outcome":"reject"}`},
	} {
		var got model.PackCase
		if err := c.Decode("case.schema.json", []byte(caseLine(over)), &got); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReadCompatibility(t *testing.T) {
	r := reg(t)
	get := func(id contract.ID) *contract.Contract {
		c, err := r.Lookup(id)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	all := []contract.ID{PackV1, ComparatorV1, ObservationV1, RunManifestV1, VerificationReportV1}
	allowed := map[contract.ID]map[contract.ID]bool{
		PackV1:               {ComparatorV1: true},
		RunManifestV1:        {PackV1: true, ObservationV1: true},
		VerificationReportV1: {PackV1: true, ObservationV1: true, RunManifestV1: true, ComparatorV1: true},
	}
	for _, reader := range all {
		for _, input := range all {
			err := r.CheckReads(get(reader), get(input))
			if want := allowed[reader][input]; want != (err == nil) {
				t.Errorf("%s reads %s: got %v, want allowed=%v", reader, input, err, want)
			} else if err != nil && codeOf(err) != contract.CodeIncompatible {
				t.Errorf("%s reads %s: got %v, want %s", reader, input, err, contract.CodeIncompatible)
			}
		}
	}
}
