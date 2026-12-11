package oracle

import (
	"context"
	"os"
	"testing"
)

// TestCasesAreParsedFromTheVerifiedRead checks that the verifier evaluates
// the cases.ndjson bytes whose digest it checked: the file is read once, and a
// later read (here returning other bytes) is never used.
func TestCasesAreParsedFromTheVerifiedRead(t *testing.T) {
	packDir, runDir := specimenCopy(t)

	reads := 0
	orig := readPackFile
	t.Cleanup(func() { readPackFile = orig })
	readPackFile = func(root *os.Root, relPath string) ([]byte, error) {
		if relPath != "cases.ndjson" {
			return orig(root, relPath)
		}
		reads++
		if reads > 1 {
			return []byte("{\"replaced\":true}\n"), nil
		}
		return orig(root, relPath)
	}

	report, err := Verify(context.Background(), runDir, packDir)
	if err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Fatalf("cases.ndjson read %d times, want 1", reads)
	}
	if report.Verdict != "pass" {
		t.Fatalf("verdict %q: %+v", report.Verdict, report.Findings)
	}
}
