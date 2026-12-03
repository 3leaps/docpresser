package pack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// corpusWithExtraRecords writes the minimal fixture, appends extra case lines
// (and their fixture files) to manifests/cases.jsonl, and commits it.
func corpusWithExtraRecords(t *testing.T, lines []string, files map[string][]byte) string {
	t.Helper()
	dir := corpusFixture(t, smokeExecution, false)
	for rel, data := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manifest := filepath.Join(dir, "manifests", "cases.jsonl")
	existing, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, []byte(string(existing)+strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "init", "-q")
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "fixture")
	return dir
}

// A JSON record in the case index is another format's record: it is skipped,
// and neither its expectations nor its input reach the pack.
func TestBindCorpus_SkipsOtherFormats(t *testing.T) {
	data := []byte("[1,]")
	jsonLine := `{"schema_version":"json-case/v1","id":"json.syntax.trailing-comma","format":"json","category":"syntax","execution":{"tier":"smoke","hazards":[]},"input":{"path":"fixtures/json/trailing-comma.json","bytes":4,"sha256":"` + sha256Hex(data) + `"},"expectations":{"syntax":{"status":"invalid","phase":"syntax"}},"review":{"rationale":"json"}}`
	dir := corpusWithExtraRecords(t, []string{jsonLine}, map[string][]byte{"fixtures/json/trailing-comma.json": data})
	outDir := filepath.Join(t.TempDir(), "pack")
	loaded, err := BindCorpus(context.Background(), dir, "smoke", outDir)
	if err != nil {
		t.Fatalf("BindCorpus failed: %v", err)
	}
	if loaded.Pack.CaseCount != 1 {
		t.Fatalf("CaseCount = %d, want 1 (the JSON record must be skipped)", loaded.Pack.CaseCount)
	}
	for _, c := range loaded.Cases {
		if c.Format != "yaml" {
			t.Fatalf("bound a %q case %q", c.Format, c.CaseID)
		}
	}
	if _, err := os.Stat(filepath.Join(outDir, "inputs", "json")); !os.IsNotExist(err) {
		t.Fatalf("pack holds JSON inputs (stat err %v)", err)
	}
}

// A YAML record of a version this binder does not read fails the bind
// rather than being read as case/v1.
func TestBindCorpus_RefusesUnknownYAMLVersion(t *testing.T) {
	line := `{"schema_version":"case/v2","id":"yaml.smoke.future","format":"yaml","category":"scalar-resolution","execution":{"tier":"smoke","hazards":[]},"input":{"path":"fixtures/yaml/simple.yaml","bytes":5,"sha256":"` + sha256Hex([]byte("a: 1\n")) + `"},"expectations":{"value":[{"profile":"yamlprims-core","profile_revision":3,"documents":[]}]},"review":{"rationale":"future"}}`
	dir := corpusWithExtraRecords(t, []string{line}, nil)
	_, err := BindCorpus(context.Background(), dir, "smoke", filepath.Join(t.TempDir(), "pack"))
	if err == nil || !strings.Contains(err.Error(), `schema_version "case/v2"`) {
		t.Fatalf("BindCorpus error = %v, want an unknown schema_version refusal", err)
	}
}

// A record with no format cannot be classified and fails the bind.
func TestBindCorpus_RefusesRecordWithoutFormat(t *testing.T) {
	line := `{"schema_version":"case/v1","id":"yaml.smoke.noformat","category":"scalar-resolution","execution":{"tier":"smoke","hazards":[]},"input":{"path":"fixtures/yaml/simple.yaml","bytes":5,"sha256":"` + sha256Hex([]byte("a: 1\n")) + `"},"expectations":{"value":[]},"review":{"rationale":"x"}}`
	dir := corpusWithExtraRecords(t, []string{line}, nil)
	_, err := BindCorpus(context.Background(), dir, "smoke", filepath.Join(t.TempDir(), "pack"))
	if err == nil || !strings.Contains(err.Error(), "has no format") {
		t.Fatalf("BindCorpus error = %v, want a missing-format refusal", err)
	}
}

// Selection members are read by exact key. A case variant or a repeated
// selection key fails the bind instead of overriding the checked value.
func TestBindCorpus_RefusesAmbiguousSelectionKeys(t *testing.T) {
	sha := sha256Hex([]byte("a: 1\n"))
	rest := `"category":"scalar-resolution","execution":{"tier":"smoke","hazards":[]},"input":{"path":"fixtures/yaml/simple.yaml","bytes":5,"sha256":"` + sha + `"},"expectations":{"value":[{"profile":"yamlprims-core","profile_revision":3,"documents":[{"t":"map","entries":[[{"t":"str","v":"a"},{"t":"int","v":"1"}]]}]}]},"review":{"rationale":"x"}}`
	variants := map[string]struct{ line, want string }{
		"version overridden by case variant": {`{"schema_version":"case/v2","SCHEMA_VERSION":"case/v1","id":"yaml.v.a","format":"yaml",` + rest, `differs from "schema_version" only in case`},
		"format spelled in another case":     {`{"schema_version":"case/v1","id":"yaml.v.b","Format":"yaml",` + rest, `differs from "format" only in case`},
		"json format overridden to yaml":     {`{"schema_version":"case/v1","id":"yaml.v.c","format":"json","Format":"yaml",` + rest, `differs from "format" only in case`},
		"format repeated":                    {`{"schema_version":"case/v1","id":"yaml.v.d","format":"json","format":"yaml",` + rest, `"format" is repeated`},
		"format not a string":                {`{"schema_version":"case/v1","id":"yaml.v.e","format":["yaml"],` + rest, `"format" must be a string`},
	}
	for name, v := range variants {
		t.Run(name, func(t *testing.T) {
			dir := corpusWithExtraRecords(t, []string{v.line}, nil)
			_, err := BindCorpus(context.Background(), dir, "smoke", filepath.Join(t.TempDir(), "pack"))
			if err == nil || !strings.Contains(err.Error(), v.want) {
				t.Fatalf("BindCorpus error = %v, want %q", err, v.want)
			}
		})
	}
}

// A record of another format is skipped before any YAML decoding, so a shape
// that the YAML record type cannot hold does not fail the bind.
func TestBindCorpus_SkipsOtherFormatsWithoutDecodingThem(t *testing.T) {
	line := `{"format":"json","schema_version":"json-case/v2","id":"json.future","expectations":{"value":{}},"execution":"not-an-object","input":7}`
	dir := corpusWithExtraRecords(t, []string{line}, nil)
	loaded, err := BindCorpus(context.Background(), dir, "smoke", filepath.Join(t.TempDir(), "pack"))
	if err != nil {
		t.Fatalf("BindCorpus failed: %v", err)
	}
	if loaded.Pack.CaseCount != 1 {
		t.Fatalf("CaseCount = %d, want 1", loaded.Pack.CaseCount)
	}
}

// A record line must be exactly one JSON object: a stray closing delimiter or
// any suffix fails the bind instead of letting a corrupt line be skipped.
func TestBindCorpus_RefusesTrailingDataAfterRecord(t *testing.T) {
	for name, line := range map[string]string{
		"extra brace":             `{"format":"json","id":"j1"}}`,
		"extra bracket":           `{"format":"json","id":"j2"}]`,
		"extra brace and suffix":  `{"format":"json","id":"j3"}} junk`,
		"second object":           `{"format":"json","id":"j4"}{"format":"yaml"}`,
		"extra bracket and value": `{"format":"json","id":"j5"}] 1`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := corpusWithExtraRecords(t, []string{line}, nil)
			_, err := BindCorpus(context.Background(), dir, "smoke", filepath.Join(t.TempDir(), "pack"))
			if err == nil {
				t.Fatalf("BindCorpus accepted a corrupt line %q", line)
			}
		})
	}
}

// readRecordEnvelope alone refuses the same lines, so the guard does not
// depend on a later decode.
func TestReadRecordEnvelope_RefusesTrailingData(t *testing.T) {
	for _, line := range []string{`{"format":"json"}}`, `{"format":"json"}]`, `{"format":"json"}} x`, `{"format":"json"} {}`} {
		if _, err := readRecordEnvelope([]byte(line)); err == nil {
			t.Fatalf("readRecordEnvelope accepted %q", line)
		}
	}
	if _, err := readRecordEnvelope([]byte(`{"format":"json"}`)); err != nil {
		t.Fatalf("readRecordEnvelope refused a valid record: %v", err)
	}
}
