// Package evidence records schema-validated run observations and manifests
// inside a confined evidence directory.
package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/3leaps/docpresser/internal/buildinfo"
	"github.com/3leaps/docpresser/internal/model"
	contracts "github.com/3leaps/docpresser/schemas/docpresser"
	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

// Recorder writes observations.ndjson and run-manifest.json inside a confined root.
type Recorder struct {
	mu          sync.Mutex
	root        *os.Root
	obsFile     *os.File
	obsHash     hash.Hash
	obsCount    int
	runID       string
	profile     string
	pack        model.BoundInput
	protocol    string
	startedAt   string
	subjects    []model.SubjectMetadata
	manifestC   *contract.Contract
	coordinator string
	obsC        *contract.Contract
	closed      bool
}

// NewRecorder initializes a confined evidence bundle directory and opens
// observations.ndjson. pack binds the pack the run reads; protocol is the
// driver protocol the coordinator speaks, and every subject's handshake must
// report the same one.
func NewRecorder(runDir, runID, profile string, pack model.BoundInput, protocol string, subjects []model.SubjectMetadata) (*Recorder, error) {
	reg, err := contracts.Registry()
	if err != nil {
		return nil, err
	}
	manifestC, err := reg.Lookup(contracts.RunManifestV1)
	if err != nil {
		return nil, err
	}
	obsC, err := reg.Lookup(contracts.ObservationV1)
	if err != nil {
		return nil, err
	}
	if _, err := reg.ResolveInput(manifestC, pack.Contract, "pack"); err != nil {
		return nil, fmt.Errorf("pack contract: %w", err)
	}
	for _, s := range subjects {
		if s.DriverProtocol != protocol {
			return nil, fmt.Errorf("subject %q handshake reports driver protocol %q, want %q", s.Name, s.DriverProtocol, protocol)
		}
	}
	if len(subjects) == 0 {
		return nil, fmt.Errorf("at least one subject is required")
	}
	// Identify the coordinator before writing anything, so a failure leaves
	// no partial bundle.
	coordinator, err := buildinfo.CoordinatorSHA256()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(runDir, 0o750); err != nil {
		return nil, fmt.Errorf("create evidence directory: %w", err)
	}
	root, err := os.OpenRoot(runDir)
	if err != nil {
		return nil, fmt.Errorf("open evidence root: %w", err)
	}
	// A run directory holds exactly one run: refuse one that already holds
	// a manifest or observations rather than replace part of an old bundle.
	if _, err := root.Lstat("run-manifest.json"); err == nil || !errors.Is(err, fs.ErrNotExist) {
		_ = root.Close()
		return nil, fmt.Errorf("run directory %s already holds run-manifest.json or cannot be checked; use a new directory", runDir)
	}
	obsFile, err := root.OpenFile("observations.ndjson", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("open observations.ndjson: %w", err)
	}
	return &Recorder{
		root:        root,
		obsFile:     obsFile,
		obsHash:     sha256.New(),
		runID:       runID,
		profile:     profile,
		pack:        pack,
		protocol:    protocol,
		startedAt:   time.Now().UTC().Format(time.RFC3339),
		subjects:    subjects,
		manifestC:   manifestC,
		coordinator: coordinator,
		obsC:        obsC,
	}, nil
}

// Record validates and appends one observation to observations.ndjson.
func (r *Recorder) Record(obs model.Observation) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return fmt.Errorf("evidence recorder is already closed")
	}
	line, err := json.Marshal(obs)
	if err != nil {
		return fmt.Errorf("marshal observation: %w", err)
	}
	if err := r.obsC.Check("observation.schema.json", line); err != nil {
		return fmt.Errorf("invalid observation for case %q: %w", obs.CaseID, err)
	}
	line = append(line, '\n')
	if _, err := r.obsFile.Write(line); err != nil {
		return fmt.Errorf("write observation: %w", err)
	}
	_, _ = r.obsHash.Write(line)
	r.obsCount++
	return nil
}

// Complete finalizes observations.ndjson and writes run-manifest.json with the given state ("complete" or "incomplete").
func (r *Recorder) Complete(state string) (*model.RunManifest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, fmt.Errorf("evidence recorder is already closed")
	}
	r.closed = true
	defer func() { _ = r.root.Close() }()

	if err := r.obsFile.Sync(); err != nil {
		_ = r.obsFile.Close()
		return nil, fmt.Errorf("sync observations.ndjson: %w", err)
	}
	if err := r.obsFile.Close(); err != nil {
		return nil, fmt.Errorf("close observations.ndjson: %w", err)
	}

	manifest := model.RunManifest{
		Contract:          r.manifestC.Ref(),
		DocpresserVersion: buildinfo.Version(),
		State:             state,
		RunID:             r.runID,
		Profile:           r.profile,
		Pack:              r.pack,
		Observations: model.ObservationSet{
			SHA256:   hex.EncodeToString(r.obsHash.Sum(nil)),
			Count:    r.obsCount,
			Contract: r.obsC.Ref(),
		},
		DriverProtocol: r.protocol,
		StartedAt:      r.startedAt,
		CompletedAt:    time.Now().UTC().Format(time.RFC3339),
		Host: model.HostMetadata{
			GOOS:              runtime.GOOS,
			GOARCH:            runtime.GOARCH,
			GoVersion:         runtime.Version(),
			NumCPU:            runtime.NumCPU(),
			CoordinatorSHA256: r.coordinator,
		},
		Subjects: r.subjects,
	}

	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal run-manifest.json: %w", err)
	}
	data = append(data, '\n')
	if err := r.manifestC.Check("run-manifest.schema.json", data); err != nil {
		return nil, fmt.Errorf("validate run-manifest.json: %w", err)
	}
	f, err := r.root.OpenFile("run-manifest.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open run-manifest.json: %w", err)
	}
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil {
		return nil, fmt.Errorf("write run-manifest.json: %w", writeErr)
	}
	if syncErr != nil {
		return nil, fmt.Errorf("sync run-manifest.json: %w", syncErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close run-manifest.json: %w", closeErr)
	}
	return &manifest, nil
}
