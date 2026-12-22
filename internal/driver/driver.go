// Package driver implements the out-of-process JSON/NDJSON subject driver client
// backed by the containment supervisor.
package driver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/3leaps/docpresser/internal/containment"
	"github.com/3leaps/docpresser/internal/model"
)

// ProtocolVersion identifies the Wave 1 stdin/stdout driver wire contract.
const ProtocolVersion = "docpresser-driver/v0"

// Request is sent as a single JSON line on stdin to a subject driver.
type Request struct {
	Version     string             `json:"version"`
	CaseID      string             `json:"case_id"`
	Format      string             `json:"format"`
	Operation   string             `json:"operation"`
	Profile     string             `json:"profile,omitempty"`
	InputBase64 string             `json:"input_base64"`
	Budgets     *model.CaseBudgets `json:"budgets,omitempty"`
}

// Response is emitted as a single JSON line on stdout by a subject driver.
type Response struct {
	Version        string   `json:"version"`
	CaseID         string   `json:"case_id"`
	Subject        string   `json:"subject,omitempty"`
	SubjectVersion string   `json:"subject_version,omitempty"`
	Status         string   `json:"status"`
	OutputSHA256   string   `json:"output_sha256,omitempty"`
	OutputBytes    *int64   `json:"output_bytes,omitempty"`
	DocumentCount  int      `json:"document_count,omitempty"`
	EventCount     int      `json:"event_count,omitempty"`
	CanonicalValue string   `json:"canonical_value,omitempty"`
	ErrorPhase     string   `json:"error_phase,omitempty"`
	ErrorCode      string   `json:"error_code,omitempty"`
	ParseNs        int64    `json:"parse_ns,omitempty"`
	EmitNs         int64    `json:"emit_ns,omitempty"`
	HazardsFound   []string `json:"hazards_found,omitempty"`
}

// HandshakeFlag is the argument that asks a driver to describe itself.
const HandshakeFlag = "--docpresser-handshake"

// Handshake is the single JSON object a driver prints for HandshakeFlag.
type Handshake struct {
	Version        string   `json:"version"`
	Subject        string   `json:"subject"`
	SubjectVersion string   `json:"subject_version"`
	Language       string   `json:"language"`
	Engine         string   `json:"engine"`
	Formats        []string `json:"formats"`
	Operations     []string `json:"operations"`
}

// Client invokes an out-of-process subject driver under containment supervision.
type Client struct {
	Name         string
	Role         string
	Command      string
	Args         []string
	DriverSHA256 string
	handshake    *Handshake
}

// NewClient constructs a subject driver client from a specification string "name=command [args...]"
// and role ("target" or "baseline").
func NewClient(specStr, role string) (*Client, error) {
	if role != "target" && role != "baseline" {
		return nil, fmt.Errorf("invalid subject role %q (want target or baseline)", role)
	}
	parts := strings.SplitN(specStr, "=", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return nil, fmt.Errorf("subject specification %q must have format <name>=<command>", specStr)
	}
	name := strings.TrimSpace(parts[0])
	fields := strings.Fields(parts[1])
	if len(fields) == 0 {
		return nil, fmt.Errorf("empty command in subject specification %q", specStr)
	}
	cmdPath := resolveCommandPath(fields[0])
	args := make([]string, len(fields)-1)
	for i, arg := range fields[1:] {
		args[i] = resolveArgPath(arg)
	}

	driverDigest := computeDriverDigest(cmdPath, args)
	return &Client{
		Name:         name,
		Role:         role,
		Command:      cmdPath,
		Args:         args,
		DriverSHA256: driverDigest,
	}, nil
}

// Handshake runs the driver once with HandshakeFlag (appended after its own
// arguments) under containment and records the identity it reports. It fails on
// any timeout, crash, oversized or malformed reply, wrong protocol version, or
// empty identity field; there is no placeholder fallback.
func (c *Client) Handshake(ctx context.Context) error {
	args := append(append([]string{}, c.Args...), HandshakeFlag)
	res, err := containment.Run(ctx, containment.Spec{
		Command:        c.Command,
		Args:           args,
		Timeout:        handshakeTimeout,
		MaxRSSBytes:    256 * 1024 * 1024,
		MaxOutputBytes: 64 * 1024,
	})
	if err != nil {
		return fmt.Errorf("subject %q handshake: %w", c.Name, err)
	}
	switch {
	case res.TimedOut:
		return fmt.Errorf("subject %q handshake timed out", c.Name)
	case res.OOMKilled, res.Crashed:
		detail := fmt.Sprintf("exit %d", res.ExitCode)
		if res.Signal != "" {
			detail += ", signal " + res.Signal
		}
		if msg := firstLine(res.Stderr); msg != "" {
			detail += ": " + msg
		}
		return fmt.Errorf("subject %q handshake exited abnormally (%s)", c.Name, detail)
	case res.OutputExceeded:
		return fmt.Errorf("subject %q handshake output exceeded the limit", c.Name)
	}
	h, err := parseHandshake(res.Stdout)
	if err != nil {
		return fmt.Errorf("subject %q handshake: %w", c.Name, err)
	}
	c.handshake = h
	return nil
}

var handshakeTimeout = 10 * time.Second

// firstLine returns the first non-empty line of b, trimmed to 200 bytes, for
// error messages.
func firstLine(b []byte) string {
	for _, line := range strings.Split(string(b), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > 200 {
				line = line[:200]
			}
			return line
		}
	}
	return ""
}

func parseHandshake(stdout []byte) (*Handshake, error) {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty reply")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var h Handshake
	if err := dec.Decode(&h); err != nil {
		return nil, fmt.Errorf("malformed reply: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("trailing data after the reply")
	}
	if h.Version != ProtocolVersion {
		return nil, fmt.Errorf("protocol version %q, want %q", h.Version, ProtocolVersion)
	}
	for field, v := range map[string]string{
		"subject": h.Subject, "subject_version": h.SubjectVersion, "language": h.Language, "engine": h.Engine,
	} {
		if strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("empty %s", field)
		}
	}
	if len(h.Formats) == 0 || len(h.Operations) == 0 {
		return nil, fmt.Errorf("formats and operations must be non-empty")
	}
	for _, list := range [][]string{h.Formats, h.Operations} {
		for _, entry := range list {
			if strings.TrimSpace(entry) == "" {
				return nil, fmt.Errorf("formats and operations must not contain empty entries")
			}
		}
	}
	return &h, nil
}

// Metadata returns the SubjectMetadata for run-manifest.json. It requires a
// completed Handshake.
func (c *Client) Metadata() (model.SubjectMetadata, error) {
	if c.handshake == nil {
		return model.SubjectMetadata{}, fmt.Errorf("subject %q has no handshake", c.Name)
	}
	h := c.handshake
	return model.SubjectMetadata{
		Name:           c.Name,
		Role:           c.Role,
		DriverSubject:  h.Subject,
		SubjectVersion: h.SubjectVersion,
		Language:       h.Language,
		Engine:         h.Engine,
		Formats:        append([]string{}, h.Formats...),
		Operations:     append([]string{}, h.Operations...),
		DriverSHA256:   c.DriverSHA256,
		DriverProtocol: h.Version,
	}, nil
}

// ExecuteCase runs a single PackCase against the subject driver inside the
// containment supervisor. The input bytes must be the case's input: their
// length and SHA-256 are checked against the case before execution, so the
// observation's input digest describes the bytes the subject received.
func (c *Client) ExecuteCase(ctx context.Context, pc model.PackCase, inputBytes []byte) (model.Observation, error) {
	sum := sha256.Sum256(inputBytes)
	if int64(len(inputBytes)) != pc.InputBytes || hex.EncodeToString(sum[:]) != pc.InputSHA256 {
		return model.Observation{}, fmt.Errorf("case %q input changed since the pack was validated: %d bytes, sha256 %s; case records %d bytes, sha256 %s",
			pc.CaseID, len(inputBytes), hex.EncodeToString(sum[:]), pc.InputBytes, pc.InputSHA256)
	}
	req := Request{
		Version:     ProtocolVersion,
		CaseID:      pc.CaseID,
		Format:      pc.Format,
		Operation:   pc.Operation,
		Profile:     pc.Profile,
		InputBase64: base64.StdEncoding.EncodeToString(inputBytes),
		Budgets:     pc.Budgets,
	}
	reqLine, err := json.Marshal(req)
	if err != nil {
		return model.Observation{}, fmt.Errorf("marshal driver request: %w", err)
	}
	reqLine = append(reqLine, '\n')

	timeout := 5 * time.Second
	var maxRSS int64 = 256 * 1024 * 1024
	var maxOut int64 = 8 * 1024 * 1024
	if pc.Budgets != nil {
		if pc.Budgets.MaxWallMs > 0 {
			timeout = time.Duration(pc.Budgets.MaxWallMs) * time.Millisecond
		}
		if pc.Budgets.MaxRSSBytes > 0 {
			maxRSS = pc.Budgets.MaxRSSBytes
		}
		if pc.Budgets.MaxOutputBytes > 0 {
			maxOut = pc.Budgets.MaxOutputBytes
		}
	}

	res, err := containment.Run(ctx, containment.Spec{
		Command:        c.Command,
		Args:           c.Args,
		Stdin:          reqLine,
		Timeout:        timeout,
		MaxRSSBytes:    maxRSS,
		MaxOutputBytes: maxOut,
	})
	if err != nil {
		return model.Observation{}, err
	}

	obs := model.Observation{
		CaseID:       pc.CaseID,
		Subject:      c.Name,
		Role:         c.Role,
		Operation:    pc.Operation,
		InputSHA256:  pc.InputSHA256,
		InputBytes:   pc.InputBytes,
		DurationNs:   res.DurationNs,
		PeakRSSBytes: peakRSS(res),
		ExitCode:     res.ExitCode,
		Signal:       res.Signal,
	}

	switch {
	case res.TimedOut:
		obs.Status = "timeout_exceeded"
		return obs, nil
	case res.OOMKilled:
		obs.Status = "oom_killed"
		return obs, nil
	case res.Crashed:
		obs.Status = "crash_signal"
		if obs.Signal == "" {
			obs.Signal = "exit_nonzero"
		}
		return obs, nil
	case res.OutputExceeded:
		obs.Status = "protocol_error"
		obs.ErrorCode = "output_exceeded"
		return obs, nil
	}

	trimmed := bytes.TrimSpace(res.Stdout)
	if len(trimmed) == 0 {
		obs.Status = "protocol_error"
		obs.ErrorCode = "empty_stdout"
		return obs, nil
	}

	var resp Response
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&resp); err != nil {
		obs.Status = "protocol_error"
		obs.ErrorCode = "malformed_json"
		return obs, nil
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		obs.Status = "protocol_error"
		obs.ErrorCode = "trailing_stdout"
		return obs, nil
	}

	if resp.Version != ProtocolVersion || resp.CaseID != pc.CaseID || !validResponseStatus(resp.Status) {
		obs.Status = "protocol_error"
		obs.ErrorCode = "invalid_envelope"
		return obs, nil
	}
	if resp.SubjectVersion != "" && (c.handshake == nil || resp.SubjectVersion != c.handshake.SubjectVersion) {
		obs.Status = "protocol_error"
		obs.ErrorCode = "subject_version_mismatch"
		return obs, nil
	}

	if resp.OutputBytes != nil && *resp.OutputBytes < int64(len(resp.CanonicalValue)) {
		// The canonical value is output the driver returned; a smaller
		// reported size contradicts it.
		obs.Status = "protocol_error"
		obs.ErrorCode = "output_bytes_below_value"
		return obs, nil
	}

	obs.Status = resp.Status
	obs.CanonicalValue = resp.CanonicalValue
	obs.OutputSHA256 = resp.OutputSHA256
	if obs.OutputSHA256 == "" && resp.CanonicalValue != "" {
		sum := sha256.Sum256([]byte(resp.CanonicalValue))
		obs.OutputSHA256 = hex.EncodeToString(sum[:])
	}
	obs.OutputBytes = responseOutputBytes(resp)
	obs.DocumentCount = resp.DocumentCount
	obs.EventCount = resp.EventCount
	obs.ErrorPhase = resp.ErrorPhase
	obs.ErrorCode = resp.ErrorCode
	obs.ParseNs = resp.ParseNs
	obs.EmitNs = resp.EmitNs
	obs.HazardsFound = resp.HazardsFound
	return obs, nil
}

func validResponseStatus(s string) bool {
	switch s {
	case "ok", "error", "refused_bounded", "unsupported":
		return true
	default:
		return false
	}
}

func resolveCommandPath(cmdPath string) string {
	if strings.ContainsRune(cmdPath, filepath.Separator) || strings.HasPrefix(cmdPath, ".") {
		if abs, err := filepath.Abs(cmdPath); err == nil {
			return abs
		}
	}
	return cmdPath
}

func resolveArgPath(arg string) string {
	if strings.HasPrefix(arg, "-") || filepath.IsAbs(arg) {
		return arg
	}
	if info, err := os.Stat(arg); err == nil && !info.IsDir() {
		if abs, aErr := filepath.Abs(arg); aErr == nil {
			return abs
		}
	}
	return arg
}

func computeDriverDigest(cmdPath string, args []string) string {
	h := sha256.New()
	resolved := cmdPath
	if p, err := exec.LookPath(cmdPath); err == nil {
		resolved = p
	}
	if !hashFileInto(h, resolved) {
		_, _ = h.Write([]byte(resolved))
	}
	for _, a := range args {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(a))
		hashFileInto(h, a)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// hashFileInto streams the contents of path into h and reports whether the
// whole file was read. On any error h is restored to its state before the
// call, so the digest is the same as hashing the file read whole.
//
// The file is never read whole: a driver command such as the Node binary is
// over 100 MB, and on Linux every driver's recorded peak memory includes the
// peak memory of docpresser itself.
func hashFileInto(h hash.Hash, path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	state, err := h.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return false
	}
	if _, err := io.Copy(h, f); err != nil {
		if rerr := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(state); rerr != nil {
			panic("driver digest: restore hash state: " + rerr.Error())
		}
		return false
	}
	return true
}

// peakRSS returns the measured peak RSS, or nil when the platform did not
// report one. An unmeasured value is never recorded as zero.
func peakRSS(res *containment.Result) *int64 {
	if !res.PeakRSSMeasured {
		return nil
	}
	v := res.PeakRSSBytes
	return &v
}

// responseOutputBytes is the output size a response establishes: the size the
// driver reported, else the length of the canonical value it returned. An
// answer that produced no output (a refusal, an error or unsupported) has
// size zero. An accepted answer with neither is unmeasured (nil), never zero.
func responseOutputBytes(resp Response) *int64 {
	var n int64
	switch {
	case resp.OutputBytes != nil:
		n = *resp.OutputBytes
	case resp.CanonicalValue != "":
		n = int64(len(resp.CanonicalValue))
	case resp.Status == "ok":
		return nil
	}
	return &n
}
