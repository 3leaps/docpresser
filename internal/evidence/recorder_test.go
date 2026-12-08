package evidence

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3leaps/docpresser/internal/generate"
	"github.com/3leaps/docpresser/internal/model"
	"github.com/3leaps/docpresser/internal/oracle"
	contracts "github.com/3leaps/docpresser/schemas/docpresser"
)

func TestRecorderEndToEndWithOracle(t *testing.T) {
	packDir := filepath.Join(t.TempDir(), "pack")
	loaded, err := generate.Generate(generate.Options{
		Seed:     7,
		Scenario: "k8s-bundle",
		Scale:    "small",
		OutDir:   packDir,
	})
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	runDir := filepath.Join(t.TempDir(), "run")
	rec, err := NewRecorder(runDir, "run-001", "synthetic-workload", model.BoundInput{SHA256: loaded.PackSHA256, Contract: loaded.Pack.Contract}, "docpresser-driver/v0", []model.SubjectMetadata{
		{
			Name:           "yamlprims-go",
			Role:           "target",
			DriverSubject:  "yamlprims-go",
			SubjectVersion: "v0.2.1 (go1.26.10)",
			Language:       "go",
			Engine:         "yamlprims-go",
			Formats:        []string{"yaml", "json"},
			Operations:     []string{"load_value"},
			DriverSHA256:   strings.Repeat("c", 64),
			DriverProtocol: "docpresser-driver/v0",
		},
	})
	if err != nil {
		t.Fatalf("NewRecorder failed: %v", err)
	}

	peakRSS := int64(2048000)
	for _, c := range loaded.Cases {
		status := "ok"
		if c.Expected.Outcome == "reject" {
			status = "error"
		}
		outBytes := int64(len(c.Expected.CanonicalValue))
		obs := model.Observation{
			CaseID:         c.CaseID,
			Subject:        "yamlprims-go",
			Role:           "target",
			Operation:      c.Operation,
			InputSHA256:    c.InputSHA256,
			InputBytes:     c.InputBytes,
			Status:         status,
			OutputSHA256:   c.Expected.OutputSHA256,
			OutputBytes:    &outBytes,
			CanonicalValue: c.Expected.CanonicalValue,
			ErrorPhase:     c.Expected.ErrorPhase,
			DurationNs:     50000,
			PeakRSSBytes:   &peakRSS,
			ExitCode:       0,
		}
		if err := rec.Record(obs); err != nil {
			t.Fatalf("Record(%s) failed: %v", c.CaseID, err)
		}
	}

	if _, err := rec.Complete("complete"); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}

	report, err := oracle.Verify(context.Background(), runDir, packDir)
	if err != nil {
		t.Fatalf("oracle.Verify failed: %v", err)
	}
	if report.Verdict != "pass" {
		t.Fatalf("Verdict = %q, want pass (findings=%+v)", report.Verdict, report.Findings)
	}
}

func TestNewRecorderRefusesBadBindings(t *testing.T) {
	reg, err := contracts.Registry()
	if err != nil {
		t.Fatal(err)
	}
	packC, err := reg.Lookup(contracts.PackV1)
	if err != nil {
		t.Fatal(err)
	}
	obsC, err := reg.Lookup(contracts.ObservationV1)
	if err != nil {
		t.Fatal(err)
	}
	subject := model.SubjectMetadata{Name: "s", Role: "target", DriverProtocol: "docpresser-driver/v0"}
	good := model.BoundInput{SHA256: strings.Repeat("a", 64), Contract: packC.Ref()}
	for name, tc := range map[string]struct {
		pack    model.BoundInput
		subject model.SubjectMetadata
		want    string
	}{
		"pack bound under another component": {model.BoundInput{SHA256: good.SHA256, Contract: obsC.Ref()}, subject, "pack contract"},
		"subject speaks another protocol":    {good, model.SubjectMetadata{Name: "s", Role: "target", DriverProtocol: "docpresser-driver/v9"}, "driver protocol"},
	} {
		_, err := NewRecorder(filepath.Join(t.TempDir(), "run"), "r", "p", tc.pack, "docpresser-driver/v0", []model.SubjectMetadata{tc.subject})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// A run directory holds one run: an existing manifest or observations file is
// never replaced, so no old manifest can be left beside new observations.
func TestNewRecorderRefusesUsedRunDirectory(t *testing.T) {
	reg, err := contracts.Registry()
	if err != nil {
		t.Fatal(err)
	}
	packC, err := reg.Lookup(contracts.PackV1)
	if err != nil {
		t.Fatal(err)
	}
	pack := model.BoundInput{SHA256: strings.Repeat("a", 64), Contract: packC.Ref()}
	subjects := []model.SubjectMetadata{{Name: "s", Role: "target", DriverProtocol: "docpresser-driver/v0"}}
	for name, existing := range map[string]string{
		"manifest":     "run-manifest.json",
		"observations": "observations.ndjson",
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "run")
			if err := os.MkdirAll(dir, 0o750); err != nil {
				t.Fatal(err)
			}
			old := []byte("previous run\n")
			if err := os.WriteFile(filepath.Join(dir, existing), old, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := NewRecorder(dir, "r", "p", pack, "docpresser-driver/v0", subjects); err == nil {
				t.Fatal("reused run directory accepted")
			}
			got, err := os.ReadFile(filepath.Join(dir, existing))
			if err != nil || string(got) != string(old) {
				t.Fatalf("existing %s changed: %q, %v", existing, got, err)
			}
		})
	}
}
