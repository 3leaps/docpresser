package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// readWholeDigest is the driver digest computed by reading each file whole,
// the definition computeDriverDigest must keep.
func readWholeDigest(cmdPath string, args []string) string {
	h := sha256.New()
	resolved := cmdPath
	if p, err := exec.LookPath(cmdPath); err == nil {
		resolved = p
	}
	if data, err := os.ReadFile(resolved); err == nil {
		_, _ = h.Write(data)
	} else {
		_, _ = h.Write([]byte(resolved))
	}
	for _, a := range args {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(a))
		if data, err := os.ReadFile(a); err == nil {
			_, _ = h.Write(data)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestComputeDriverDigestMatchesWholeFileDigest(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "driver-bin")
	if err := os.WriteFile(bin, []byte(strings.Repeat("driver bytes ", 10000)), 0o700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(script, []byte("export {};\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		cmd  string
		args []string
	}{
		"binary only":                {bin, nil},
		"binary and script":          {bin, []string{script, "--flag", "value"}},
		"empty file argument":        {bin, []string{empty}},
		"directory argument":         {bin, []string{dir, script}},
		"missing file argument":      {bin, []string{filepath.Join(dir, "absent"), script}},
		"missing command":            {filepath.Join(dir, "no-such-driver"), []string{script}},
		"directory as command":       {dir, []string{script}},
		"command and argument equal": {bin, []string{bin}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := computeDriverDigest(c.cmd, c.args)
			want := readWholeDigest(c.cmd, c.args)
			if got != want {
				t.Fatalf("digest %s, want %s", got, want)
			}
		})
	}
}

// TestComputeDriverDigestDoesNotHoldFiles checks that hashing a large driver
// file does not raise docpresser's peak memory. On Linux a driver's recorded
// peak memory includes docpresser's own, so reading a large driver binary
// whole (Node's is over 100 MB) made later drivers look over their limit.
func TestComputeDriverDigestDoesNotHoldFiles(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads peak memory from /proc/self/status")
	}
	big := filepath.Join(t.TempDir(), "big-driver")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	const size = 256 << 20
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	before := peakRSSKiB(t)
	computeDriverDigest(big, []string{big})
	after := peakRSSKiB(t)
	if grew := after - before; grew > 32<<10 {
		t.Fatalf("peak memory grew by %d KiB hashing a %d MiB file twice", grew, size>>20)
	}
}

func peakRSSKiB(t *testing.T) int64 {
	t.Helper()
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "VmHWM:"); ok {
			fields := strings.Fields(rest)
			if len(fields) == 2 && fields[1] == "kB" {
				n, err := strconv.ParseInt(fields[0], 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				return n
			}
		}
	}
	t.Fatal("no VmHWM in /proc/self/status")
	return 0
}
