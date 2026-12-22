package driver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/3leaps/docpresser/internal/containment"
	"github.com/3leaps/docpresser/internal/model"
)

func buildFaultDriver(t *testing.T) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "faultdriver")
	if runtime.GOOS == "windows" {
		binPath += ".exe"
	}
	buildCmd := exec.Command("go", "build", "-o", binPath, "./testdata/faultdriver")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build faultdriver failed: %v\n%s", err, string(out))
	}
	return binPath
}

func TestHandshakeRecordsDriverIdentity(t *testing.T) {
	binPath := buildFaultDriver(t)
	// The CLI name differs from the driver's own subject so the two cannot be confused.
	client, err := NewClient("fault-probe="+binPath, "target")
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	if _, err := client.Metadata(); err == nil {
		t.Fatal("Metadata succeeded before Handshake; a placeholder version must never be recorded")
	}
	if err := client.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake failed: %v", err)
	}
	meta, err := client.Metadata()
	if err != nil {
		t.Fatalf("Metadata failed: %v", err)
	}
	if meta.SubjectVersion != "faultdriver-1.0.0" || meta.Language != "go" || meta.Engine != "faultdriver" ||
		len(meta.Formats) != 1 || meta.Formats[0] != "yaml" || len(meta.Operations) != 1 || meta.Operations[0] != "load_value" {
		t.Fatalf("Metadata did not record the handshake: %+v", meta)
	}
	if meta.DriverSubject != "faultdriver" {
		t.Fatalf("Metadata did not record the driver's subject: %+v", meta)
	}
	if meta.Name != "fault-probe" || meta.Role != "target" || meta.DriverSHA256 != client.DriverSHA256 {
		t.Fatalf("Metadata lost client identity: %+v", meta)
	}
}

func TestHandshakeRejectsFaultyReplies(t *testing.T) {
	binPath := buildFaultDriver(t)
	old := handshakeTimeout
	// Long enough for a loaded host to start the driver; only "hang" needs
	// it to expire.
	handshakeTimeout = 5 * time.Second
	t.Cleanup(func() { handshakeTimeout = old })
	cases := map[string]string{
		"silent":         "empty reply",
		"bad_json":       "malformed reply",
		"wrong_protocol": "protocol version",
		"empty_version":  "empty subject_version",
		"no_formats":     "formats and operations must be non-empty",
		"blank_format":   "must not contain empty entries",
		"null_operation": "must not contain empty entries",
		"extra_field":    "malformed reply",
		"trailing":       "trailing data",
		"hang":           "timed out",
		"crash":          "exited abnormally (exit 3: faultdriver: engine unavailable)",
	}
	for mode, want := range cases {
		t.Run(mode, func(t *testing.T) {
			client, err := NewClient("faultdriver="+binPath+" --handshake="+mode, "target")
			if err != nil {
				t.Fatalf("NewClient failed: %v", err)
			}
			err = client.Handshake(context.Background())
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("Handshake(%s) error = %v, want it to mention %q", mode, err, want)
			}
			if _, mErr := client.Metadata(); mErr == nil {
				t.Fatalf("Metadata succeeded after a failed handshake (%s)", mode)
			}
		})
	}
}

func TestFaultDriverAllSixModes(t *testing.T) {
	binPath := buildFaultDriver(t)

	client, err := NewClient("faultdriver="+binPath, "target")
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	if err := client.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake failed: %v", err)
	}

	modes := []struct {
		mode       string
		wantStatus string
		wantCode   string
	}{
		{mode: "clean_pass", wantStatus: "ok"},
		{mode: "refused_bounded", wantStatus: "refused_bounded"},
		{mode: "crash_sigabrt", wantStatus: "crash_signal"},
		{mode: "memory_spike", wantStatus: "oom_killed"},
		{mode: "rss_spike", wantStatus: "oom_killed"},
		{mode: "infinite_hang", wantStatus: "timeout_exceeded"},
		{mode: "truncated_json", wantStatus: "protocol_error"},
		{mode: "version_mismatch", wantStatus: "protocol_error", wantCode: "subject_version_mismatch"},
	}

	// The memory ceiling must sit above this test process's own memory: on
	// Linux a child's peak RSS can include the parent's at exec. MemStats.Sys
	// never decreases, so it bounds the process's Go memory so far; the
	// margin covers the binary and non-Go memory.
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	maxRSS := int64(64 * 1024 * 1024)
	if c := int64(ms.Sys) + 64*1024*1024; c > maxRSS {
		maxRSS = c
	}

	for _, tc := range modes {
		t.Run(tc.mode, func(t *testing.T) {
			if tc.mode == "rss_spike" && runtime.GOOS == "windows" {
				t.Skip("peak RSS is not recorded on Windows")
			}
			raw := []byte(tc.mode + "\n")
			if tc.mode == "rss_spike" {
				raw = []byte(fmt.Sprintf("rss_spike:%d\n", maxRSS+32*1024*1024))
			}
			sum := sha256.Sum256(raw)
			wallMs := int64(2000)
			if tc.mode == "infinite_hang" {
				wallMs = 150
			}
			pc := model.PackCase{
				CaseID:      "fault." + tc.mode,
				Format:      "yaml",
				Axis:        "containment",
				Profile:     "diabolical-containment",
				Operation:   "load_value",
				InputPath:   "inputs/yaml/" + tc.mode + ".yaml",
				InputSHA256: hex.EncodeToString(sum[:]),
				InputBytes:  int64(len(raw)),
				Expected: model.CaseExpectation{
					Outcome: "refused_bounded",
				},
				// rss_spike allocates more than this ceiling; memory_spike
				// only reports out-of-memory on stderr.
				Budgets: &model.CaseBudgets{
					MaxWallMs:   wallMs,
					MaxRSSBytes: maxRSS,
				},
			}

			obs, err := client.ExecuteCase(context.Background(), pc, raw)
			if err != nil {
				t.Fatalf("ExecuteCase(%s) failed: %v", tc.mode, err)
			}
			if obs.Status != tc.wantStatus {
				t.Fatalf("mode %s: Status = %q, want %q (obs=%+v)", tc.mode, obs.Status, tc.wantStatus, obs)
			}
			if !containment.PeakRSSReported {
				if obs.PeakRSSBytes != nil {
					t.Fatalf("mode %s: PeakRSSBytes = %d on a platform that does not report it", tc.mode, *obs.PeakRSSBytes)
				}
			} else if obs.PeakRSSBytes == nil {
				t.Fatalf("mode %s: PeakRSSBytes not measured; this platform reports rusage", tc.mode)
			} else if tc.mode == "rss_spike" && *obs.PeakRSSBytes <= pc.Budgets.MaxRSSBytes {
				t.Fatalf("mode rss_spike: PeakRSSBytes = %d, want > %d", *obs.PeakRSSBytes, pc.Budgets.MaxRSSBytes)
			}
			if obs.PeakRSSBytes != nil && tc.mode != "rss_spike" && tc.mode != "memory_spike" && *obs.PeakRSSBytes > pc.Budgets.MaxRSSBytes {
				t.Fatalf("mode %s: PeakRSSBytes = %d exceeds %d", tc.mode, *obs.PeakRSSBytes, pc.Budgets.MaxRSSBytes)
			}
			if tc.wantCode != "" && obs.ErrorCode != tc.wantCode {
				t.Fatalf("mode %s: ErrorCode = %q, want %q", tc.mode, obs.ErrorCode, tc.wantCode)
			}
		})
	}
}

func TestPeakRSSRecordsOnlyMeasurements(t *testing.T) {
	if got := peakRSS(&containment.Result{PeakRSSBytes: 0, PeakRSSMeasured: false}); got != nil {
		t.Fatalf("unmeasured: %d, want nil", *got)
	}
	if got := peakRSS(&containment.Result{PeakRSSBytes: 0, PeakRSSMeasured: true}); got == nil || *got != 0 {
		t.Fatalf("measured zero: %v, want 0", got)
	}
	if got := peakRSS(&containment.Result{PeakRSSBytes: 4096, PeakRSSMeasured: true}); got == nil || *got != 4096 {
		t.Fatalf("measured: %v, want 4096", got)
	}
}

// TestExecuteCaseRefusesChangedInput checks that the bytes handed to the
// subject are the case's input: a different length or digest is refused
// before anything runs, so an observation never carries the case's digest
// for other bytes.
func TestExecuteCaseRefusesChangedInput(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "ran")
	// The subject is this test binary re-run as a probe that creates the
	// sentinel; the path is an argument, never shell text.
	client := &Client{Name: "probe", Role: "target", Command: os.Args[0], Args: []string{"-test.run=^TestProbeSubjectProcess$", "--", probeSentinelFlag, sentinel}}
	orig := []byte(`{"a":1}`)
	sum := sha256.Sum256(orig)
	pc := model.PackCase{CaseID: "c1", Operation: "load_value", InputSHA256: hex.EncodeToString(sum[:]), InputBytes: int64(len(orig))}
	for name, in := range map[string][]byte{
		"longer":         []byte(`{"a":1} `),
		"same length":    []byte(`{"a":2}`),
		"empty":          {},
		"shorter prefix": []byte(`{"a":1`),
	} {
		if _, err := client.ExecuteCase(context.Background(), pc, in); err == nil || !strings.Contains(err.Error(), "input changed since the pack was validated") {
			t.Errorf("%s: err = %v, want a changed-input refusal", name, err)
		}
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("the subject ran on changed input (stat err %v)", err)
	}
	// The case's own bytes are sent: the subject runs (its empty reply is a
	// protocol error, not a refusal to execute).
	obs, err := client.ExecuteCase(context.Background(), pc, orig)
	if err != nil {
		t.Fatalf("the case input was refused: %v", err)
	}
	if _, statErr := os.Stat(sentinel); statErr != nil {
		t.Fatalf("the subject did not run on the case input: %v (status %q)", statErr, obs.Status)
	}
	if obs.InputSHA256 != pc.InputSHA256 || obs.InputBytes != pc.InputBytes {
		t.Fatalf("observation input %s/%d, want %s/%d", obs.InputSHA256, obs.InputBytes, pc.InputSHA256, pc.InputBytes)
	}
}

func TestResponseOutputBytes(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	for name, tc := range map[string]struct {
		resp Response
		want *int64
	}{
		"reported":                         {Response{Status: "ok", OutputBytes: n(9)}, n(9)},
		"reported zero":                    {Response{Status: "ok", OutputBytes: n(0)}, n(0)},
		"reported wins over value":         {Response{Status: "ok", OutputBytes: n(9), CanonicalValue: "abc"}, n(9)},
		"derived from the canonical value": {Response{Status: "ok", CanonicalValue: "abc"}, n(3)},
		"accepted without a size":          {Response{Status: "ok", OutputSHA256: "00"}, nil},
		"refusal":                          {Response{Status: "refused_bounded"}, n(0)},
		"error":                            {Response{Status: "error"}, n(0)},
		"unsupported":                      {Response{Status: "unsupported"}, n(0)},
		"refusal reporting a size":         {Response{Status: "error", OutputBytes: n(4)}, n(4)},
	} {
		got := responseOutputBytes(tc.resp)
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

const (
	probeSentinelFlag = "--docpresser-probe-sentinel"
	probeReplyFlag    = "--docpresser-probe-reply"
)

// TestProbeSubjectProcess is not a test: run as a subject by
// TestExecuteCaseRefusesChangedInput, it creates the file named after
// probeSentinelFlag and exits. Run normally it does nothing.
func TestProbeSubjectProcess(t *testing.T) {
	args := os.Args
	for i, a := range args {
		if a == probeReplyFlag && i+1 < len(args) {
			_, _ = os.Stdout.WriteString(args[i+1] + "\n")
			os.Exit(0)
		}
		if a == probeSentinelFlag && i+1 < len(args) {
			if err := os.WriteFile(args[i+1], nil, 0o600); err != nil {
				os.Exit(3)
			}
			os.Exit(0)
		}
	}
}

// TestRetainedOutputBoundsTheReportedSize checks that a driver cannot report
// fewer output bytes than the canonical value it returned.
func TestRetainedOutputBoundsTheReportedSize(t *testing.T) {
	in := []byte(`{"a":1}`)
	sum := sha256.Sum256(in)
	pc := model.PackCase{CaseID: "c1", Operation: "load_value", InputSHA256: hex.EncodeToString(sum[:]), InputBytes: int64(len(in))}
	value := strings.Repeat("v", 20)
	for name, tc := range map[string]struct {
		size     string
		status   string
		code     string
		outBytes int64
	}{
		"below the value": {`,"output_bytes":19`, "protocol_error", "output_bytes_below_value", -1},
		"zero":            {`,"output_bytes":0`, "protocol_error", "output_bytes_below_value", -1},
		"equal":           {`,"output_bytes":20`, "ok", "", 20},
		"above the value": {`,"output_bytes":64`, "ok", "", 64},
		"omitted":         {``, "ok", "", 20},
	} {
		reply := fmt.Sprintf(`{"version":%q,"case_id":"c1","status":"ok","canonical_value":%q%s}`, ProtocolVersion, value, tc.size)
		client := &Client{Name: "probe", Role: "target", Command: os.Args[0], Args: []string{"-test.run=^TestProbeSubjectProcess$", "--", probeReplyFlag, reply}}
		obs, err := client.ExecuteCase(context.Background(), pc, in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if obs.Status != tc.status || obs.ErrorCode != tc.code {
			t.Errorf("%s: status %q code %q, want %q %q", name, obs.Status, obs.ErrorCode, tc.status, tc.code)
		}
		if tc.outBytes >= 0 && (obs.OutputBytes == nil || *obs.OutputBytes != tc.outBytes) {
			t.Errorf("%s: output_bytes %v, want %d", name, obs.OutputBytes, tc.outBytes)
		}
	}
}
