package oracle

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	contracts "github.com/3leaps/docpresser/schemas/docpresser"
	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

// specimenCopy copies corpus/v1/valid-smoke into a temporary directory.
func specimenCopy(t *testing.T) (packDir, runDir string) {
	t.Helper()
	src := filepath.Join("..", "..", "corpus", "v1", "valid-smoke")
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dst, "pack"), filepath.Join(dst, "run")
}

// editJSON rewrites a JSON file through a generic map.
func editJSON(t *testing.T, path string, edit func(map[string]any)) {
	t.Helper()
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
	if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func findingCodes(t *testing.T, runDir, packDir string) []string {
	t.Helper()
	report, err := Verify(context.Background(), runDir, packDir)
	if err != nil {
		t.Fatal(err)
	}
	codes := make([]string, 0, len(report.Findings))
	for _, f := range report.Findings {
		codes = append(codes, f.Code)
	}
	if report.Verdict != "fail" {
		t.Fatalf("verdict %q, findings %v", report.Verdict, codes)
	}
	return codes
}

func TestReportRecordsInputsAsRead(t *testing.T) {
	packDir, runDir := specimenCopy(t)
	report, err := Verify(context.Background(), runDir, packDir)
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict != "pass" {
		t.Fatalf("verdict %q: %+v", report.Verdict, report.Findings)
	}
	in := report.Inputs
	for name, got := range map[string]struct {
		sha string
		id  string
	}{
		"pack":         {in.Pack.SHA256, idOf(in.Pack.Contract)},
		"run_manifest": {in.RunManifest.SHA256, idOf(in.RunManifest.Contract)},
		"observations": {in.Observations.SHA256, idOf(in.Observations.Contract)},
	} {
		if len(got.sha) != 64 || got.id == "" {
			t.Errorf("%s recorded as %+v", name, got)
		}
	}
	if in.Pack.Contract.ID != "docpresser.pack/1" || in.RunManifest.Contract.ID != "docpresser.run-manifest/1" ||
		in.Observations.Contract.ID != "docpresser.observation/1" || report.Comparator == nil ||
		report.Comparator.ID != "docpresser.comparator/1" || report.Contract.ID != "docpresser.verification-report/1" {
		t.Fatalf("contracts %+v comparator %+v report %+v", in, report.Comparator, report.Contract)
	}
	packBytes, err := os.ReadFile(filepath.Join(packDir, "pack.json"))
	if err != nil {
		t.Fatal(err)
	}
	if in.Pack.SHA256 != sha256Hex(packBytes) {
		t.Fatalf("pack sha256 %s is not the digest of pack.json", in.Pack.SHA256)
	}
}

func idOf(r *contract.Ref) string {
	if r == nil {
		return ""
	}
	return r.ID
}

func TestVerifyRefusesBadBindings(t *testing.T) {
	for name, tc := range map[string]struct {
		file string
		edit func(map[string]any)
		want string
	}{
		"manifest pack contract digest": {"run/run-manifest.json", func(m map[string]any) {
			m["pack"].(map[string]any)["contract"].(map[string]any)["sha256"] = strings.Repeat("a", 64)
		}, "contract_digest_mismatch"},
		"observations bound to a pack contract": {"run/run-manifest.json", func(m map[string]any) {
			pc := m["pack"].(map[string]any)["contract"]
			m["observations"].(map[string]any)["contract"] = pc
		}, "invalid_run_manifest"},
		"subject protocol differs": {"run/run-manifest.json", func(m map[string]any) {
			m["subjects"].([]any)[0].(map[string]any)["driver_protocol"] = "docpresser-driver/v9"
		}, "driver_protocol_mismatch"},
		"pack revision unsupported": {"pack/pack.json", func(m map[string]any) {
			m["contract"].(map[string]any)["id"] = "docpresser.pack/2"
		}, "contract_unsupported"},
		"pack digest other": {"pack/pack.json", func(m map[string]any) {
			m["contract"].(map[string]any)["sha256"] = strings.Repeat("b", 64)
		}, "contract_digest_mismatch"},
		"manifest is a pack": {"run/run-manifest.json", func(m map[string]any) {
			pc := m["pack"].(map[string]any)["contract"]
			for k := range m {
				delete(m, k)
			}
			m["contract"] = pc
		}, "contract_incompatible"},
	} {
		t.Run(name, func(t *testing.T) {
			packDir, runDir := specimenCopy(t)
			base := filepath.Dir(packDir)
			editJSON(t, filepath.Join(base, tc.file), tc.edit)
			codes := findingCodes(t, runDir, packDir)
			for _, c := range codes {
				if c == tc.want {
					return
				}
			}
			t.Fatalf("findings %v, want %s", codes, tc.want)
		})
	}
}

// A case line whose member names differ only in case is refused, not decoded
// with the variant overwriting the field.
func TestVerifyRefusesCaseVariantMembers(t *testing.T) {
	packDir, runDir := specimenCopy(t)
	casesPath := filepath.Join(packDir, "cases.ndjson")
	data, err := os.ReadFile(casesPath)
	if err != nil {
		t.Fatal(err)
	}
	mutated := bytes.Replace(data, []byte(`"outcome":"accept"`), []byte(`"outcome":"accept","Outcome":"reject"`), 1)
	if bytes.Equal(mutated, data) {
		t.Fatal("specimen has no outcome to vary")
	}
	if err := os.WriteFile(casesPath, mutated, 0o600); err != nil {
		t.Fatal(err)
	}
	// Re-bind the pack inventory so only the case line differs.
	editJSON(t, filepath.Join(packDir, "pack.json"), func(m map[string]any) {
		f := m["files"].([]any)[0].(map[string]any)
		f["sha256"] = sha256Hex(mutated)
		f["bytes"] = len(mutated)
	})
	codes := findingCodes(t, runDir, packDir)
	if len(codes) == 0 || codes[0] != "invalid_cases_ndjson" {
		t.Fatalf("findings %v", codes)
	}
}

func TestVerifyRefusesComparatorBinding(t *testing.T) {
	packDir, runDir := specimenCopy(t)
	editJSON(t, filepath.Join(packDir, "pack.json"), func(m map[string]any) {
		m["comparator"].(map[string]any)["sha256"] = strings.Repeat("c", 64)
	})
	codes := findingCodes(t, runDir, packDir)
	if len(codes) == 0 || codes[0] != "contract_digest_mismatch" {
		t.Fatalf("findings %v", codes)
	}
}

// The report contract's read table is checked for every input, independent
// of the component check.
func TestInputsMustBeReadableByTheReport(t *testing.T) {
	reg, err := contracts.Registry()
	if err != nil {
		t.Fatal(err)
	}
	packC, err := reg.Lookup(contracts.PackV1)
	if err != nil {
		t.Fatal(err)
	}
	// A reader that reads only the comparator contract.
	ic := inputContracts{reg: reg, reportC: packC}
	manifest, err := os.ReadFile(filepath.Join("..", "..", "corpus", "v1", "valid-smoke", "run", "run-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ic.open(manifest, "run-manifest"); contractCode(err, "") != contract.CodeIncompatible {
		t.Fatalf("open: got %v", err)
	}
	manifestC, err := reg.Lookup(contracts.RunManifestV1)
	if err != nil {
		t.Fatal(err)
	}
	obsRef := func() contract.Ref {
		c, _ := reg.Lookup(contracts.ObservationV1)
		return c.Ref()
	}()
	if _, err := ic.resolve(manifestC, obsRef, "observation"); contractCode(err, "") != contract.CodeIncompatible {
		t.Fatalf("resolve: got %v", err)
	}
}

// An input that could not be read is recorded with neither digest nor
// contract, even when the manifest names its contract.
func TestUnreadObservationsRecordNothing(t *testing.T) {
	for name, breakIt := range map[string]func(path string) error{
		"missing":   os.Remove,
		"directory": func(p string) error { _ = os.Remove(p); return os.Mkdir(p, 0o750) },
	} {
		t.Run(name, func(t *testing.T) {
			packDir, runDir := specimenCopy(t)
			if err := breakIt(filepath.Join(runDir, "observations.ndjson")); err != nil {
				t.Fatal(err)
			}
			report, err := Verify(context.Background(), runDir, packDir)
			if err != nil {
				t.Fatal(err)
			}
			if report.Verdict != "fail" {
				t.Fatalf("verdict %q", report.Verdict)
			}
			if obs := report.Inputs.Observations; obs.SHA256 != "" || obs.Contract != nil {
				t.Fatalf("unread observations recorded as %+v", obs)
			}
			if report.Inputs.RunManifest.Contract == nil || report.Inputs.Pack.Contract == nil {
				t.Fatalf("read inputs not recorded: %+v", report.Inputs)
			}
		})
	}
}
