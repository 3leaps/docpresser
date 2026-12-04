package cmd

import (
	"bytes"
	"io"
	"os"
	"testing"

	"github.com/3leaps/docpresser/internal/buildinfo"

	"github.com/fulmenhq/gofulmen/appidentity"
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

// Without a link-time version the command prints the version evidence
// records, not a separate default.
func TestVersionCommand_UnlinkedMatchesBuildInfo(t *testing.T) {
	SetVersionInfo("dev", "unknown", "unknown")
	t.Cleanup(func() { SetVersionInfo("dev", "unknown", "unknown") })

	cmd := newVersionCmd(&appidentity.Identity{BinaryName: "docpresser"})
	out := captureStdout(t, func() {
		if err := cmd.Execute(); err != nil {
			t.Fatalf("version command returned error: %v", err)
		}
	})
	if want := "docpresser " + buildinfo.Version() + "\n"; out != want {
		t.Fatalf("expected %q, got %q", want, out)
	}
	if got := getVersionString(); got != buildinfo.Version() {
		t.Fatalf("envinfo version %q differs from buildinfo %q", got, buildinfo.Version())
	}
}
