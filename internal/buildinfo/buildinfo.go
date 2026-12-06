// Package buildinfo reports the docpresser build version recorded in evidence.
package buildinfo

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"sync"
)

var (
	mu            sync.RWMutex
	version       string
	readBuildInfo = debug.ReadBuildInfo
)

// SetVersion records the version injected at link time (main.version).
func SetVersion(v string) {
	mu.Lock()
	defer mu.Unlock()
	version = v
}

// Version returns the docpresser build version: the link-time version when set,
// otherwise the module version Go recorded for this binary (for example from
// `go install github.com/3leaps/docpresser/cmd/docpresser@v0.1.0`), otherwise "dev".
func Version() string {
	mu.RLock()
	v, read := version, readBuildInfo
	mu.RUnlock()
	return resolve(v, read)
}

func resolve(linked string, read func() (*debug.BuildInfo, bool)) string {
	if linked != "" && linked != "dev" {
		return linked
	}
	if info, ok := read(); ok && info != nil {
		if mv := info.Main.Version; mv != "" && mv != "(devel)" {
			return mv
		}
	}
	return "dev"
}

// OverrideReadBuildInfo replaces the build-info reader and returns a function
// that restores the previous one. It exists so tests in other packages can
// supply a module version; production code never calls it.
func OverrideReadBuildInfo(read func() (*debug.BuildInfo, bool)) (restore func()) {
	mu.Lock()
	previous := readBuildInfo
	readBuildInfo = read
	mu.Unlock()
	return func() {
		mu.Lock()
		readBuildInfo = previous
		mu.Unlock()
	}
}

var coordinatorOnce = sync.OnceValues(func() (string, error) {
	path := "/proc/self/exe" // on Linux, always the executing image
	if runtime.GOOS != "linux" {
		var err error
		if path, err = os.Executable(); err != nil {
			return "", fmt.Errorf("coordinator executable: %w", err)
		}
	}
	return fileDigest(path)
})

// CoordinatorSHA256 returns the SHA-256 of the coordinator executable, read
// once per process. On Linux it is the executing image (/proc/self/exe). On
// other platforms it is the file at the executable's path when first read;
// a replacement or modification of that file is not detected. It fails if
// the executable cannot be read. The value is self-reported and is not an
// attestation: a modified coordinator can report any digest.
func CoordinatorSHA256() (string, error) {
	return coordinatorOnce()
}

// fileDigest hashes the regular file at path.
func fileDigest(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- the process's own executable
	if err != nil {
		return "", fmt.Errorf("coordinator executable: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("coordinator executable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("coordinator executable %s is not a regular file", path)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("coordinator executable: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
