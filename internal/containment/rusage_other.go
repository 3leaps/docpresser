//go:build !unix

package containment

import (
	"os"
	"os/exec"
)

func configureProcessGroup(_ *exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// extractProcessTelemetry reports no peak RSS: this platform's process state
// does not carry it, so it is unmeasured rather than zero.
func extractProcessTelemetry(_ *os.ProcessState) (peakRSSBytes int64, measured bool, signalName string) {
	return 0, false, ""
}
