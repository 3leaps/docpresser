package buildinfo

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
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

func TestFileDigestRefusesWhatItCannotHash(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "exe")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := fileDigest(path)
	sum := sha256.Sum256([]byte("original"))
	if err != nil || got != hex.EncodeToString(sum[:]) {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := fileDigest(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing executable accepted")
	}
	if _, err := fileDigest(dir); err == nil {
		t.Fatal("directory accepted")
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		locked := filepath.Join(dir, "locked")
		if err := os.WriteFile(locked, []byte("x"), 0o000); err != nil {
			t.Fatal(err)
		}
		if _, err := fileDigest(locked); err == nil {
			t.Fatal("unreadable executable accepted")
		}
	}
}

// TestHelperCoordinatorProcess runs only as the helper process of
// TestLinuxDigestIsTheExecutingImage.
func TestHelperCoordinatorProcess(t *testing.T) {
	if os.Getenv("DOCPRESSER_COORDINATOR_HELPER") != "1" {
		t.Skip("helper process only")
	}
	fmt.Println("ready")
	if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
		fmt.Println("error: stdin:", err)
		os.Exit(0)
	}
	if d, err := CoordinatorSHA256(); err != nil {
		fmt.Println("error:", err)
	} else {
		fmt.Println("digest:", d)
	}
	os.Exit(0)
}

// On Linux a coordinator process whose executable path is replaced while it
// runs still reports the digest of the image it is executing. Other
// platforms make no such guarantee.
func TestLinuxDigestIsTheExecutingImage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the executing-image guarantee is Linux-only")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "coordinator")
	if err := os.WriteFile(exe, original, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestHelperCoordinatorProcess$")
	cmd.Env = append(os.Environ(), "DOCPRESSER_COORDINATOR_HELPER=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	lines := bufio.NewScanner(stdout)
	next := func(prefix string) string {
		for lines.Scan() {
			if strings.HasPrefix(lines.Text(), prefix) {
				return lines.Text()
			}
		}
		t.Fatalf("helper ended before %q: %v", prefix, lines.Err())
		return ""
	}
	next("ready")

	replacement := filepath.Join(dir, "replacement")
	if err := os.WriteFile(replacement, append(append([]byte(nil), original...), 0), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, exe); err != nil {
		t.Fatal(err)
	}
	if _, err := stdin.Write([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	got := next("")
	for !strings.HasPrefix(got, "digest:") && !strings.HasPrefix(got, "error:") {
		got = next("")
	}
	sum := sha256.Sum256(original)
	if want := "digest: " + hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
