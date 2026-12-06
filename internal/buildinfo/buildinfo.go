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

// The running executable's path and file identity, captured when the process
// starts so a later replacement of the file at that path is detected.
var (
	startExePath     string
	startExeIdentity os.FileInfo
	startExeErr      error
)

func init() {
	startExePath, startExeErr = os.Executable()
	if startExeErr == nil {
		startExeIdentity, startExeErr = os.Stat(startExePath)
	}
}

var coordinatorOnce = sync.OnceValues(func() (string, error) {
	if startExeErr != nil {
		return "", fmt.Errorf("coordinator executable: %w", startExeErr)
	}
	path := startExePath
	if runtime.GOOS == "linux" {
		// Always the executing image, even if the path was replaced.
		path = "/proc/self/exe"
	}
	return executableDigest(path, startExeIdentity)
})

// CoordinatorSHA256 returns the SHA-256 of the coordinator executable. On
// Linux it hashes the executing image (/proc/self/exe). Elsewhere it hashes
// the file at the executable's path, which must still be the file found there
// when this package initialized; a replacement that lands before then is not
// detected, so the digest can be the replacement's. It fails if the
// executable cannot be read or has been replaced since initialization.
//
// The value is self-reported and is not an attestation: a modified
// coordinator can report any digest.
func CoordinatorSHA256() (string, error) {
	return coordinatorOnce()
}

// executableDigest hashes the file at path through one open handle, after
// requiring that handle to be the file identified by want.
func executableDigest(path string, want os.FileInfo) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- the process's own executable
	if err != nil {
		return "", fmt.Errorf("coordinator executable: %w", err)
	}
	defer func() { _ = f.Close() }()
	got, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("coordinator executable: %w", err)
	}
	if !got.Mode().IsRegular() || !os.SameFile(got, want) {
		return "", fmt.Errorf("coordinator executable %s is not the file the process started from", path)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("coordinator executable: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
