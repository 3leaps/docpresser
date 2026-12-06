// Package buildinfo reports the docpresser build version recorded in evidence.
package buildinfo

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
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

// CoordinatorSHA256 returns the SHA-256 of the running executable. If the
// executable cannot be read it returns the digest of a fixed marker string.
func CoordinatorSHA256() string {
	exe, err := os.Executable()
	if err == nil {
		if data, readErr := os.ReadFile(exe); readErr == nil {
			sum := sha256.Sum256(data)
			return hex.EncodeToString(sum[:])
		}
	}
	sum := sha256.Sum256([]byte("docpresser coordinator executable unreadable"))
	return hex.EncodeToString(sum[:])
}
