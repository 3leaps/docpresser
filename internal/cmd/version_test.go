package cmd

import (
	"bytes"
	"context"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/fulmenhq/gofulmen/appidentity"
	"github.com/fulmenhq/gofulmen/logging"

	"github.com/3leaps/docpresser/internal/buildinfo"
	"github.com/3leaps/docpresser/internal/config"
)

func TestVersionCommand_Default(t *testing.T) {
	SetVersionInfo("1.2.3", "abc123", "2026-01-01T00:00:00Z")

	identity := &appidentity.Identity{
		BinaryName: "docpresser",
	}

	cmd := newVersionCmd(identity)
	out := captureStdout(t, func() {
		if err := cmd.Execute(); err != nil {
			t.Fatalf("version command returned error: %v", err)
		}
	})

	expected := "docpresser 1.2.3\n"
	if out != expected {
		t.Fatalf("expected version output %q, got %q", expected, out)
	}
}

func TestVersionCommand_Extended(t *testing.T) {
	SetVersionInfo("2.0.0", "deadbeef", "2026-02-02T12:00:00Z")

	identity := &appidentity.Identity{
		BinaryName: "docpresser",
	}

	cmd := newVersionCmd(identity)
	cmd.SetArgs([]string{"--extended"})

	out := captureStdout(t, func() {
		if err := cmd.Execute(); err != nil {
			t.Fatalf("version --extended returned error: %v", err)
		}
	})

	if !bytes.Contains([]byte(out), []byte("Version:         2.0.0")) {
		t.Fatalf("expected extended output to include version, got %q", out)
	}
	if !bytes.Contains([]byte(out), []byte("Application:     docpresser")) {
		t.Fatalf("expected application identity in extended output, got %q", out)
	}
	if !bytes.Contains([]byte(out), []byte("Commit:          deadbeef")) {
		t.Fatalf("expected commit in extended output")
	}
	if !bytes.Contains([]byte(out), []byte("Fulmen Crucible:")) {
		t.Fatalf("expected Fulmen Crucible label in extended output")
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	os.Stdout = w

	fn()

	_ = w.Close()
	os.Stdout = orig

	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return buf.String()
}

// Without a link-time version, every version print site reports the module
// version Go recorded (as for a go install build), the value evidence records.
func TestVersionOutputUsesModuleVersionWhenUnlinked(t *testing.T) {
	const moduleVersion = "v9.8.7"
	restore := buildinfo.OverrideReadBuildInfo(func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: moduleVersion}}, true
	})
	t.Cleanup(restore)
	SetVersionInfo("dev", "unknown", "unknown")
	t.Cleanup(func() { SetVersionInfo("dev", "unknown", "unknown") })

	if got := buildinfo.Version(); got != moduleVersion {
		t.Fatalf("buildinfo.Version() = %q, want %q", got, moduleVersion)
	}
	identity := &appidentity.Identity{BinaryName: "docpresser"}

	out := captureStdout(t, func() {
		if err := newVersionCmd(identity).Execute(); err != nil {
			t.Fatalf("version command returned error: %v", err)
		}
	})
	if want := "docpresser " + moduleVersion + "\n"; out != want {
		t.Fatalf("version output %q, want %q", out, want)
	}

	extended := newVersionCmd(identity)
	extended.SetArgs([]string{"--extended"})
	out = captureStdout(t, func() {
		if err := extended.Execute(); err != nil {
			t.Fatalf("version --extended returned error: %v", err)
		}
	})
	if !bytes.Contains([]byte(out), []byte("Version:         "+moduleVersion+"\n")) {
		t.Fatalf("extended output lacks module version: %q", out)
	}

	envOut := captureStderr(t, func() {
		logger, err := logging.NewCLI(identity.BinaryName)
		if err != nil {
			t.Fatalf("logger init failed: %v", err)
		}
		Initialize(context.Background(), identity, logger, &config.Config{})
		if err := newEnvinfoCmd(identity).Execute(); err != nil {
			t.Fatalf("envinfo command returned error: %v", err)
		}
	})
	var versionLine string
	for _, line := range strings.Split(envOut, "\n") {
		if strings.Contains(line, "\t  Version:     ") {
			versionLine = line
			break
		}
	}
	if versionLine == "" {
		t.Fatalf("envinfo output has no Version line: %q", envOut)
	}
	if !strings.Contains(versionLine, "\t  Version:     "+moduleVersion+"\t") {
		t.Fatalf("envinfo displayed version is not %q: %q", moduleVersion, versionLine)
	}
	if !strings.Contains(versionLine, `"version": "`+moduleVersion+`"`) {
		t.Fatalf("envinfo version field is not %q: %q", moduleVersion, versionLine)
	}
}
