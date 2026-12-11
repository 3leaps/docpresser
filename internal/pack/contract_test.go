package pack

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3leaps/docpresser/internal/model"
	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

func writeSamplePack(t *testing.T) string {
	t.Helper()
	outDir := filepath.Join(t.TempDir(), "pack")
	raw := []byte("key: value\n")
	c := model.PackCase{
		CaseID: "c1", Format: "yaml", Axis: "correctness", Profile: "smoke", Operation: "load_value",
		InputPath: "inputs/a.yaml", InputSHA256: sha256Hex(raw), InputBytes: int64(len(raw)),
		Expected: model.CaseExpectation{Outcome: "accept"},
	}
	if _, err := WritePack(outDir, model.Pack{PackKind: "synthetic", FormatFamily: "yaml", Tier: "smoke"},
		[]model.PackCase{c}, map[string][]byte{c.InputPath: raw}); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAndValidatePack(outDir); err != nil {
		t.Fatalf("unmodified pack: %v", err)
	}
	return outDir
}

// rewritePack edits pack.json through a generic map.
func rewritePack(t *testing.T, dir string, edit func(map[string]any)) {
	t.Helper()
	path := filepath.Join(dir, "pack.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	edit(doc)
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRefusesComparatorBinding(t *testing.T) {
	dir := writeSamplePack(t)
	rewritePack(t, dir, func(m map[string]any) {
		m["comparator"].(map[string]any)["sha256"] = strings.Repeat("c", 64)
	})
	_, err := LoadAndValidatePack(dir)
	if err == nil || !strings.Contains(err.Error(), "comparator") || !strings.Contains(err.Error(), contract.CodeDigestMismatch) {
		t.Fatalf("got %v", err)
	}
}

func TestLoadRefusesLegacyPack(t *testing.T) {
	_, err := LoadAndValidatePack(filepath.Join("..", "..", "corpus", "v0", "valid-smoke", "pack"))
	if err == nil || !strings.Contains(err.Error(), contract.CodeLegacyV0) || !strings.Contains(err.Error(), "v0.2.5") {
		t.Fatalf("got %v", err)
	}
}

// A case member whose name differs only in case is refused rather than
// overwriting the field.
func TestLoadRefusesCaseVariantMembers(t *testing.T) {
	dir := writeSamplePack(t)
	casesPath := filepath.Join(dir, "cases.ndjson")
	data, err := os.ReadFile(casesPath)
	if err != nil {
		t.Fatal(err)
	}
	mutated := bytes.Replace(data, []byte(`"outcome":"accept"`), []byte(`"outcome":"accept","Outcome":"reject"`), 1)
	if bytes.Equal(mutated, data) {
		t.Fatal("no outcome to vary")
	}
	if err := os.WriteFile(casesPath, mutated, 0o600); err != nil {
		t.Fatal(err)
	}
	rewritePack(t, dir, func(m map[string]any) {
		f := m["files"].([]any)[0].(map[string]any)
		f["sha256"] = sha256Hex(mutated)
		f["bytes"] = len(mutated)
	})
	_, err = LoadAndValidatePack(dir)
	if err == nil || !strings.Contains(err.Error(), "cases.ndjson line 1") {
		t.Fatalf("got %v", err)
	}
}
