package buildinfo

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCoordinatorDigestOfRunningExecutable(t *testing.T) {
	got, err := CoordinatorSHA256()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got != hex.EncodeToString(sum[:]) {
		t.Fatalf("digest %s is not the running executable's", got)
	}
}

func TestExecutableDigestBindsToStartIdentity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "exe")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	start, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := executableDigest(path, start)
	sum := sha256.Sum256([]byte("original"))
	if err != nil || got != hex.EncodeToString(sum[:]) {
		t.Fatalf("got %q, %v", got, err)
	}

	// A different file renamed over the path is not the started executable.
	repl := filepath.Join(dir, "replacement")
	if err := os.WriteFile(repl, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(repl, path); err != nil {
		t.Fatal(err)
	}
	if _, err := executableDigest(path, start); err == nil || !strings.Contains(err.Error(), "not the file the process started from") {
		t.Fatalf("replaced executable: got %v", err)
	}

	if _, err := executableDigest(filepath.Join(dir, "missing"), start); err == nil {
		t.Fatal("missing executable accepted")
	}
	if _, err := executableDigest(dir, start); err == nil {
		t.Fatal("directory accepted")
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		locked := filepath.Join(dir, "locked")
		if err := os.WriteFile(locked, []byte("x"), 0o000); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(locked)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := executableDigest(locked, info); err == nil {
			t.Fatal("unreadable executable accepted")
		}
	}
}
