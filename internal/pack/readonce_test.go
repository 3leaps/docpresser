package pack

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestCasesAreParsedFromTheVerifiedRead checks that the loader parses the
// cases.ndjson bytes it verified against pack.json: the file is read once, and
// a later read (here returning other bytes) is never used.
func TestCasesAreParsedFromTheVerifiedRead(t *testing.T) {
	packDir := filepath.Join("..", "..", "corpus", "v1", "valid-smoke", "pack")
	want, err := LoadAndValidatePack(packDir)
	if err != nil {
		t.Fatal(err)
	}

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

	got, err := LoadAndValidatePack(packDir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if reads != 1 {
		t.Fatalf("cases.ndjson read %d times, want 1", reads)
	}
	if !reflect.DeepEqual(got.Cases, want.Cases) {
		t.Fatalf("cases differ from the verified bytes")
	}
}
