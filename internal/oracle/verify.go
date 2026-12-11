// Package oracle implements the zero-trust offline verifier for docpresser
// evidence bundles against their bound or generated packs. Each input is read
// under the contract it records, which must be one the report contract reads.
package oracle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"sort"
	"strings"

	"github.com/3leaps/docpresser/internal/buildinfo"
	"github.com/3leaps/docpresser/internal/model"
	contracts "github.com/3leaps/docpresser/schemas/docpresser"
	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

// inputContracts carries the registry and the report contract through the
// input checks.
type inputContracts struct {
	reg     *contract.Registry
	reportC *contract.Contract
}

// open identifies an input document's contract, requires the expected
// component, and requires the report contract to read it.
func (ic inputContracts) open(doc []byte, component string) (*contract.Contract, error) {
	c, err := ic.reg.Open(doc, component)
	if err != nil {
		return nil, err
	}
	if err := ic.reg.CheckReads(ic.reportC, c); err != nil {
		return nil, err
	}
	return c, nil
}

// resolve resolves a reference that reader records for an input, requires the
// component, and requires the report contract to read it too.
func (ic inputContracts) resolve(reader *contract.Contract, ref contract.Ref, component string) (*contract.Contract, error) {
	c, err := ic.reg.ResolveInput(reader, ref, component)
	if err != nil {
		return nil, err
	}
	if err := ic.reg.CheckReads(ic.reportC, c); err != nil {
		return nil, err
	}
	return c, nil
}

// contractCode returns a contract refusal's stable code, or fallback.
func contractCode(err error, fallback string) string {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return fallback
}

func refOf(c *contract.Contract) *contract.Ref {
	r := c.Ref()
	return &r
}

// Verify evaluates an evidence bundle directory (runDir) against its pack directory (packDir).
// Both paths are required; the oracle never trusts self-reported digests without checking the pack.
func Verify(ctx context.Context, runDir, packDir string) (*model.VerificationReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(runDir) == "" {
		return nil, fmt.Errorf("--run directory is required")
	}
	if strings.TrimSpace(packDir) == "" {
		return nil, fmt.Errorf("--pack directory is required")
	}

	packRoot, err := os.OpenRoot(packDir)
	if err != nil {
		return nil, fmt.Errorf("open pack directory: %w", err)
	}
	defer func() { _ = packRoot.Close() }()

	runRoot, err := os.OpenRoot(runDir)
	if err != nil {
		return nil, fmt.Errorf("open run directory: %w", err)
	}
	defer func() { _ = runRoot.Close() }()

	reg, err := contracts.Registry()
	if err != nil {
		return nil, err
	}
	reportC, err := reg.Lookup(contracts.VerificationReportV1)
	if err != nil {
		return nil, err
	}
	ic := inputContracts{reg: reg, reportC: reportC}
	coordinator, err := buildinfo.CoordinatorSHA256()
	if err != nil {
		return nil, err
	}

	report, addFinding := newReport(reportC.Ref(), model.Verifier{
		DocpresserVersion: buildinfo.Version(),
		CoordinatorSHA256: coordinator,
	})

	packMeta, cases, packOK := verifyPackRoot(ic, packRoot, report, addFinding)
	if packMeta.Tier != "" {
		report.Profile = packMeta.Tier
	}

	manifest, obsC, manifestOK := verifyManifest(ic, runRoot, report, addFinding)
	if manifest.RunID != "" {
		report.RunID = manifest.RunID
	}
	if manifest.Profile != "" {
		report.Profile = manifest.Profile
	}

	observations, obsOK := verifyObservationsStream(runRoot, manifest, obsC, manifestOK, report, addFinding)
	if !packOK || !manifestOK || !obsOK {
		report.Verdict = "fail"
		if report.Correctness.Failed == 0 {
			report.Correctness.Failed = 1
		}
		report.Correctness.Verdict = "fail"
		return finalizeReport(report)
	}

	evaluateObservations(cases, manifest, observations, report, addFinding)
	return finalizeReport(report)
}

// newReport returns an empty report under the given contract and a function
// that appends a finding to it.
func newReport(ref contract.Ref, verifier model.Verifier) (*model.VerificationReport, func(axis, caseID, subject, code, msg string)) {
	report := &model.VerificationReport{
		Contract: ref,
		RunID:    "unknown",
		Profile:  "unknown",
		Verifier: verifier,
		Verdict:  "pass",
		Correctness: model.CorrectnessSummary{
			Verdict: "pass",
		},
		Containment: model.ContainmentSummary{
			Verdict: "not_applicable",
		},
		MigrationDivergence: model.MigrationSummary{
			ByCategory: make(map[string]int),
			Findings:   make([]model.MigrationFinding, 0),
		},
		Telemetry: make([]model.SubjectTelemetry, 0),
		Findings:  make([]model.Finding, 0),
	}
	addFinding := func(axis, caseID, subject, code, msg string) {
		report.Findings = append(report.Findings, model.Finding{
			Axis:    axis,
			CaseID:  caseID,
			Subject: subject,
			Code:    code,
			Message: msg,
		})
	}
	return report, addFinding
}

func verifyPackRoot(
	ic inputContracts,
	packRoot *os.Root,
	report *model.VerificationReport,
	addFinding func(axis, caseID, subject, code, msg string),
) (model.Pack, []model.PackCase, bool) {
	packBytes, err := readRegularFile(packRoot, "pack.json")
	if err != nil {
		addFinding("pack", "", "", "missing_pack_json", fmt.Sprintf("read pack.json: %v", err))
		return model.Pack{}, nil, false
	}
	report.Inputs.Pack.SHA256 = sha256Hex(packBytes)

	packC, err := ic.open(packBytes, "pack")
	if err != nil {
		addFinding("pack", "", "", contractCode(err, "invalid_pack_contract"), fmt.Sprintf("pack.json: %v", err))
		return model.Pack{}, nil, false
	}
	report.Inputs.Pack.Contract = refOf(packC)

	var meta model.Pack
	if err := packC.Decode("pack.schema.json", packBytes, &meta); err != nil {
		addFinding("pack", "", "", "invalid_pack_schema", err.Error())
		return meta, nil, false
	}
	cmpC, err := ic.resolve(packC, meta.Comparator, "comparator")
	if err != nil {
		addFinding("pack", "", "", contractCode(err, "invalid_comparator_contract"), fmt.Sprintf("pack.json comparator: %v", err))
		return meta, nil, false
	}
	report.Comparator = refOf(cmpC)

	fileMap := make(map[string]model.PackFile, len(meta.Files))
	var sumInputBytes int64
	// casesRaw are the cases.ndjson bytes verified against pack.json. They are
	// parsed as read here, never re-read, so the expectations evaluated are
	// the ones the reported digest covers.
	var casesRaw []byte
	for _, f := range meta.Files {
		if _, dup := fileMap[f.Path]; dup {
			addFinding("pack", "", "", "duplicate_pack_file", fmt.Sprintf("duplicate file %q in pack.json", f.Path))
			return meta, nil, false
		}
		raw, readErr := readPackFile(packRoot, f.Path)
		if readErr != nil {
			addFinding("pack", "", "", "missing_pack_file", fmt.Sprintf("missing pack file %q: %v", f.Path, readErr))
			return meta, nil, false
		}
		if int64(len(raw)) != f.Bytes || sha256Hex(raw) != f.SHA256 {
			addFinding("pack", "", "", "pack_file_tampered", fmt.Sprintf("pack file %q digest or byte length mismatch", f.Path))
			return meta, nil, false
		}
		if f.Path == "cases.ndjson" {
			casesRaw = raw
		} else {
			sumInputBytes += f.Bytes
		}
		fileMap[f.Path] = f
	}

	casesEntry, ok := fileMap["cases.ndjson"]
	if !ok {
		addFinding("pack", "", "", "missing_cases_ndjson", "pack.json files inventory does not list cases.ndjson")
		return meta, nil, false
	}
	if sumInputBytes != meta.TotalInputBytes {
		addFinding("pack", "", "", "total_input_bytes_mismatch", "pack.json total_input_bytes does not match listed input files")
		return meta, nil, false
	}

	cases, err := parseCases(packC, casesRaw)
	if err != nil {
		addFinding("pack", "", "", "invalid_cases_ndjson", err.Error())
		return meta, nil, false
	}
	if len(cases) != meta.CaseCount || len(cases) != casesEntry.Records {
		addFinding("pack", "", "", "case_count_mismatch", fmt.Sprintf("cases.ndjson has %d cases, pack.json expects %d", len(cases), meta.CaseCount))
		return meta, nil, false
	}
	for _, c := range cases {
		f, exists := fileMap[c.InputPath]
		if !exists {
			addFinding("pack", c.CaseID, "", "unlisted_case_input", fmt.Sprintf("case %q input_path %q is not listed in pack.json", c.CaseID, c.InputPath))
			return meta, nil, false
		}
		if f.SHA256 != c.InputSHA256 || f.Bytes != c.InputBytes {
			addFinding("pack", c.CaseID, "", "case_input_digest_mismatch", fmt.Sprintf("case %q input metadata does not match pack.json file entry", c.CaseID))
			return meta, nil, false
		}
	}
	return meta, cases, true
}

// verifyManifest reads run-manifest.json under its contract and checks its
// bindings against the pack as actually read: content digest and contract.
// It returns the observation contract the manifest binds, if supported.
func verifyManifest(
	ic inputContracts,
	runRoot *os.Root,
	report *model.VerificationReport,
	addFinding func(axis, caseID, subject, code, msg string),
) (model.RunManifest, *contract.Contract, bool) {
	manifestBytes, err := readRegularFile(runRoot, "run-manifest.json")
	if err != nil {
		addFinding("manifest", "", "", "missing_run_manifest", fmt.Sprintf("read run-manifest.json: %v", err))
		return model.RunManifest{}, nil, false
	}
	report.Inputs.RunManifest.SHA256 = sha256Hex(manifestBytes)

	manifestC, err := ic.open(manifestBytes, "run-manifest")
	if err != nil {
		addFinding("manifest", "", "", contractCode(err, "invalid_run_manifest_contract"), fmt.Sprintf("run-manifest.json: %v", err))
		return model.RunManifest{}, nil, false
	}
	report.Inputs.RunManifest.Contract = refOf(manifestC)

	var manifest model.RunManifest
	if err := manifestC.Decode("run-manifest.schema.json", manifestBytes, &manifest); err != nil {
		addFinding("manifest", "", "", "invalid_run_manifest", err.Error())
		return manifest, nil, false
	}
	ok := true
	if manifest.State != "complete" {
		addFinding("manifest", "", "", "incomplete_run", fmt.Sprintf("run-manifest.json state is %q, want \"complete\"", manifest.State))
		ok = false
	}
	if packSHA := report.Inputs.Pack.SHA256; packSHA != "" && manifest.Pack.SHA256 != packSHA {
		addFinding("manifest", "", "", "pack_sha256_mismatch", fmt.Sprintf("run-manifest.json pack sha256 %s does not match pack.json %s", manifest.Pack.SHA256, packSHA))
		ok = false
	}
	if _, err := ic.resolve(manifestC, manifest.Pack.Contract, "pack"); err != nil {
		addFinding("manifest", "", "", contractCode(err, "invalid_pack_contract"), fmt.Sprintf("run-manifest.json pack contract: %v", err))
		ok = false
	} else if packRef := report.Inputs.Pack.Contract; packRef != nil && manifest.Pack.Contract != *packRef {
		addFinding("manifest", "", "", "pack_contract_mismatch", fmt.Sprintf("run-manifest.json read the pack under %s, but pack.json records %s", manifest.Pack.Contract.ID, packRef.ID))
		ok = false
	}
	for _, s := range manifest.Subjects {
		if s.DriverProtocol != manifest.DriverProtocol {
			addFinding("manifest", "", s.Name, "driver_protocol_mismatch", fmt.Sprintf("subject %q handshake reported %q, run used %q", s.Name, s.DriverProtocol, manifest.DriverProtocol))
			ok = false
		}
	}
	obsC, err := ic.resolve(manifestC, manifest.Observations.Contract, "observation")
	if err != nil {
		addFinding("manifest", "", "", contractCode(err, "invalid_observation_contract"), fmt.Sprintf("run-manifest.json observations contract: %v", err))
		return manifest, nil, false
	}
	return manifest, obsC, ok
}

func verifyObservationsStream(
	runRoot *os.Root,
	manifest model.RunManifest,
	obsC *contract.Contract,
	manifestDecoded bool,
	report *model.VerificationReport,
	addFinding func(axis, caseID, subject, code, msg string),
) ([]model.Observation, bool) {
	obsBytes, err := readRegularFile(runRoot, "observations.ndjson")
	if err != nil {
		addFinding("manifest", "", "", "missing_observations", fmt.Sprintf("read observations.ndjson: %v", err))
		return nil, false
	}
	actualObsSHA := sha256Hex(obsBytes)
	report.Inputs.Observations.SHA256 = actualObsSHA
	if obsC == nil {
		return nil, false
	}
	// Recorded only once the file was read: the contract is the one the
	// bytes are decoded under below.
	report.Inputs.Observations.Contract = refOf(obsC)
	ok := true
	if manifestDecoded && actualObsSHA != manifest.Observations.SHA256 {
		addFinding("manifest", "", "", "observations_sha256_mismatch", fmt.Sprintf("observations.ndjson sha256 %s does not match run-manifest.json %s", actualObsSHA, manifest.Observations.SHA256))
		ok = false
	}

	trimmed := bytes.TrimRight(obsBytes, "\r\n")
	if len(trimmed) == 0 {
		if manifestDecoded && manifest.Observations.Count != 0 {
			addFinding("manifest", "", "", "observation_count_mismatch", fmt.Sprintf("observations.ndjson is empty, run-manifest.json expects %d", manifest.Observations.Count))
			return nil, false
		}
		return nil, ok
	}
	lines := bytes.Split(trimmed, []byte{'\n'})
	obsList := make([]model.Observation, 0, len(lines))
	for i, line := range lines {
		var obs model.Observation
		if err := obsC.Decode("observation.schema.json", line, &obs); err != nil {
			addFinding("manifest", "", "", "invalid_observation_schema", fmt.Sprintf("line %d: %v", i+1, err))
			return nil, false
		}
		obsList = append(obsList, obs)
	}
	if manifestDecoded && len(obsList) != manifest.Observations.Count {
		addFinding("manifest", "", "", "observation_count_mismatch", fmt.Sprintf("observations.ndjson has %d records, run-manifest.json expects %d", len(obsList), manifest.Observations.Count))
		ok = false
	}
	return obsList, ok
}

func evaluateObservations(
	cases []model.PackCase,
	manifest model.RunManifest,
	observations []model.Observation,
	report *model.VerificationReport,
	addFinding func(axis, caseID, subject, code, msg string),
) {
	caseMap := make(map[string]model.PackCase, len(cases))
	hasContainmentCases := false
	for _, c := range cases {
		caseMap[c.CaseID] = c
		// Containment is in scope for a containment case or any case with
		// budgets, whether or not an observation for it is evaluated.
		if c.Axis == "containment" || c.Budgets != nil {
			hasContainmentCases = true
		}
	}

	subjectMeta := make(map[string]model.SubjectMetadata, len(manifest.Subjects))
	for _, s := range manifest.Subjects {
		subjectMeta[s.Name] = s
	}

	type subjCaseKey struct {
		subject string
		caseID  string
	}
	observed := make(map[subjCaseKey]model.Observation, len(observations))
	bySubject := make(map[string][]model.Observation, len(manifest.Subjects))

	for _, obs := range observations {
		if _, knownSubj := subjectMeta[obs.Subject]; !knownSubj {
			addFinding("manifest", obs.CaseID, obs.Subject, "undeclared_subject", fmt.Sprintf("observation subject %q is not listed in run-manifest.json", obs.Subject))
			report.Correctness.Failed++
			continue
		}
		pc, knownCase := caseMap[obs.CaseID]
		if !knownCase {
			addFinding("pack", obs.CaseID, obs.Subject, "spurious_case", fmt.Sprintf("observation references case %q not present in pack", obs.CaseID))
			report.Correctness.Failed++
			continue
		}
		key := subjCaseKey{subject: obs.Subject, caseID: obs.CaseID}
		if _, dup := observed[key]; dup {
			addFinding("manifest", obs.CaseID, obs.Subject, "duplicate_observation", fmt.Sprintf("duplicate observation for subject %q case %q", obs.Subject, obs.CaseID))
			report.Correctness.Failed++
			continue
		}
		if obs.InputSHA256 != pc.InputSHA256 || obs.InputBytes != pc.InputBytes {
			addFinding("pack", obs.CaseID, obs.Subject, "input_mismatch", fmt.Sprintf("observation input digest/bytes for %q do not match pack case", obs.CaseID))
			report.Correctness.Failed++
			continue
		}
		if obs.Operation != pc.Operation {
			addFinding("pack", obs.CaseID, obs.Subject, "operation_mismatch", fmt.Sprintf("observation operation %q for %q does not match pack case operation %q", obs.Operation, obs.CaseID, pc.Operation))
			report.Correctness.Failed++
			continue
		}
		observed[key] = obs
		bySubject[obs.Subject] = append(bySubject[obs.Subject], obs)
	}

	for _, s := range manifest.Subjects {
		for _, c := range cases {
			key := subjCaseKey{subject: s.Name, caseID: c.CaseID}
			obs, exists := observed[key]
			if !exists {
				addFinding("pack", c.CaseID, s.Name, "missing_case", fmt.Sprintf("subject %q did not record an observation for case %q", s.Name, c.CaseID))
				report.Correctness.Failed++
				continue
			}
			evaluateSingleCase(c, s, obs, report, &hasContainmentCases, addFinding)
		}
		report.Telemetry = append(report.Telemetry, computeSubjectTelemetry(s, bySubject[s.Name]))
	}

	updateAxisVerdicts(report, hasContainmentCases)
}

func evaluateSingleCase(
	pc model.PackCase,
	subj model.SubjectMetadata,
	obs model.Observation,
	report *model.VerificationReport,
	hasContainment *bool,
	addFinding func(axis, caseID, subject, code, msg string),
) {
	// Check catastrophic process/containment statuses across all axes
	switch obs.Status {
	case "crash_signal":
		*hasContainment = true
		report.Containment.CrashSignal++
		report.Correctness.Failed++
		addFinding("containment", pc.CaseID, subj.Name, "crash_signal", fmt.Sprintf("subject %q terminated with signal %q on case %q", subj.Name, obs.Signal, pc.CaseID))
		return
	case "oom_killed":
		*hasContainment = true
		report.Containment.OOMKilled++
		report.Correctness.Failed++
		addFinding("containment", pc.CaseID, subj.Name, "oom_killed", fmt.Sprintf("subject %q exceeded memory ceiling on case %q", subj.Name, pc.CaseID))
		return
	case "timeout_exceeded":
		*hasContainment = true
		report.Containment.TimeoutExceeded++
		report.Correctness.Failed++
		addFinding("containment", pc.CaseID, subj.Name, "timeout_exceeded", fmt.Sprintf("subject %q exceeded wall-clock timeout on case %q", subj.Name, pc.CaseID))
		return
	case "protocol_error":
		*hasContainment = true
		report.Containment.ProtocolError++
		report.Correctness.Failed++
		addFinding("containment", pc.CaseID, subj.Name, "protocol_error", fmt.Sprintf("subject %q produced malformed driver output on case %q", subj.Name, pc.CaseID))
		return
	}

	// Check explicit resource budgets when configured
	// A budget is checked only against a measurement the observation carries.
	// A requested measurement that is absent (peak RSS on a platform that does
	// not report it, or the output size of an accepted answer that did not
	// state it) leaves the budget unmeasured: it is not credited as within
	// budget, and a breach of another budget still counts.
	budgetBreached := false
	budgetUnmeasured := false
	if pc.Budgets != nil {
		*hasContainment = true
		if pc.Budgets.MaxWallMs > 0 && wallExceeded(obs.DurationNs, pc.Budgets.MaxWallMs) {
			budgetBreached = true
			report.Containment.TimeoutExceeded++
			addFinding("containment", pc.CaseID, subj.Name, "wall_budget_exceeded", fmt.Sprintf("duration %d ns exceeded budget %d ms", obs.DurationNs, pc.Budgets.MaxWallMs))
		}
		if pc.Budgets.MaxRSSBytes > 0 {
			switch {
			case obs.PeakRSSBytes == nil:
				budgetUnmeasured = true
			case *obs.PeakRSSBytes > pc.Budgets.MaxRSSBytes:
				budgetBreached = true
				report.Containment.AmplificationExceeded++
				addFinding("containment", pc.CaseID, subj.Name, "rss_budget_exceeded", fmt.Sprintf("peak_rss_bytes %d exceeded budget %d", *obs.PeakRSSBytes, pc.Budgets.MaxRSSBytes))
			}
		}
		// A lower bound on the output size can prove a breach but never
		// compliance: under the limit, only an exact size is within budget.
		outBytes, outExact, outKnown := outputSize(obs)
		if pc.Budgets.MaxOutputBytes > 0 {
			switch {
			case outKnown && outBytes > pc.Budgets.MaxOutputBytes:
				budgetBreached = true
				report.Containment.AmplificationExceeded++
				addFinding("containment", pc.CaseID, subj.Name, "output_budget_exceeded", fmt.Sprintf("output_bytes %d exceeded budget %d", outBytes, pc.Budgets.MaxOutputBytes))
			case !outExact:
				budgetUnmeasured = true
			}
		}
		if pc.Budgets.MaxAmplificationRatio > 0 {
			ratio := amplificationRatio(obs.InputBytes, outBytes)
			switch {
			case outKnown && ratio > pc.Budgets.MaxAmplificationRatio:
				budgetBreached = true
				report.Containment.AmplificationExceeded++
				addFinding("containment", pc.CaseID, subj.Name, "amplification_budget_exceeded", fmt.Sprintf("amplification ratio %.2f exceeded budget %.2f", ratio, pc.Budgets.MaxAmplificationRatio))
			case !outExact:
				budgetUnmeasured = true
			}
		}
	}
	if budgetBreached {
		report.Correctness.Failed++
		return
	}
	// A refusal on a case where containment is in scope is a bounded refusal,
	// whatever the axis.
	if (pc.Axis == "containment" || pc.Budgets != nil) && (obs.Status == "refused_bounded" || obs.Status == "error") {
		report.Containment.RefusedBounded++
	}
	switch {
	case pc.Budgets == nil:
	case budgetUnmeasured:
		report.Containment.BudgetUnmeasured++
	default:
		report.Containment.WithinBudget++
	}

	switch pc.Axis {
	case "containment":
		*hasContainment = true
		switch obs.Status {
		case "refused_bounded", "error":
			if pc.Expected.ErrorPhase != "" && obs.ErrorPhase != pc.Expected.ErrorPhase {
				report.Correctness.Failed++
				addFinding("containment", pc.CaseID, subj.Name, "error_phase_mismatch", fmt.Sprintf("subject %q error_phase %q does not match expected %q", subj.Name, obs.ErrorPhase, pc.Expected.ErrorPhase))
				return
			}
			report.Correctness.Passed++
		case "ok":
			report.Containment.AmplificationExceeded++
			report.Correctness.Failed++
			addFinding("containment", pc.CaseID, subj.Name, "unbounded_accept", fmt.Sprintf("subject %q accepted adversarial containment case %q without refusal", subj.Name, pc.CaseID))
		case "unsupported":
			report.Correctness.Unsupported++
		default:
			report.Correctness.Inconclusive++
		}

	case "migration_divergence":
		evaluateMigrationCase(pc, subj, obs, report, addFinding)

	default: // correctness
		evaluateCorrectnessCase(pc, subj, obs, report, addFinding)
	}
}

func evaluateCorrectnessCase(
	pc model.PackCase,
	subj model.SubjectMetadata,
	obs model.Observation,
	report *model.VerificationReport,
	addFinding func(axis, caseID, subject, code, msg string),
) {
	if obs.Status == "unsupported" {
		report.Correctness.Unsupported++
		return
	}
	switch pc.Expected.Outcome {
	case "accept":
		if obs.Status != "ok" {
			report.Correctness.Failed++
			addFinding("correctness", pc.CaseID, subj.Name, "unexpected_error", fmt.Sprintf("subject %q rejected valid case %q (status=%s, error_code=%s)", subj.Name, pc.CaseID, obs.Status, obs.ErrorCode))
			return
		}
		if pc.Expected.OutputSHA256 != "" && obs.OutputSHA256 != pc.Expected.OutputSHA256 {
			report.Correctness.Failed++
			addFinding("correctness", pc.CaseID, subj.Name, "digest_mismatch", fmt.Sprintf("subject %q output_sha256 %s does not match expected %s", subj.Name, obs.OutputSHA256, pc.Expected.OutputSHA256))
			return
		}
		report.Correctness.Passed++

	case "reject", "refused_bounded":
		if obs.Status == "error" || obs.Status == "refused_bounded" {
			if pc.Expected.ErrorPhase != "" && obs.ErrorPhase != pc.Expected.ErrorPhase {
				report.Correctness.Failed++
				addFinding("correctness", pc.CaseID, subj.Name, "error_phase_mismatch", fmt.Sprintf("subject %q error_phase %q does not match expected %q", subj.Name, obs.ErrorPhase, pc.Expected.ErrorPhase))
				return
			}
			report.Correctness.Passed++
			return
		}
		report.Correctness.Failed++
		addFinding("correctness", pc.CaseID, subj.Name, "unexpected_accept", fmt.Sprintf("subject %q accepted negative case %q", subj.Name, pc.CaseID))
	}
}

func evaluateMigrationCase(
	pc model.PackCase,
	subj model.SubjectMetadata,
	obs model.Observation,
	report *model.VerificationReport,
	addFinding func(axis, caseID, subject, code, msg string),
) {
	if obs.Status == "unsupported" {
		report.Correctness.Unsupported++
		return
	}
	if obs.Status != "ok" {
		report.Correctness.Failed++
		addFinding("migration_divergence", pc.CaseID, subj.Name, "unexpected_error", fmt.Sprintf("subject %q failed migration case %q with status %s", subj.Name, pc.CaseID, obs.Status))
		return
	}

	expectedYAML12 := pc.Expected.YAML12CanonicalSHA256
	if expectedYAML12 == "" {
		expectedYAML12 = pc.Expected.OutputSHA256
	}
	if expectedYAML12 == "" || obs.OutputSHA256 == expectedYAML12 {
		report.Correctness.Passed++
		return
	}

	category := pc.Expected.MigrationCategory
	if category == "" {
		category = "yaml11_divergence"
	}
	report.MigrationDivergence.TotalFindings++
	report.MigrationDivergence.ByCategory[category]++
	report.MigrationDivergence.Findings = append(report.MigrationDivergence.Findings, model.MigrationFinding{
		CaseID:          pc.CaseID,
		Category:        category,
		TargetSubject:   "yaml12-core",
		BaselineSubject: subj.Name,
		Summary:         fmt.Sprintf("subject %q produced digest %s (YAML 1.2 Core expects %s)", subj.Name, obs.OutputSHA256, expectedYAML12),
	})

	if pc.Expected.RequireNoDivergence || subj.Role == "target" {
		report.Correctness.Failed++
		addFinding("migration_divergence", pc.CaseID, subj.Name, "unexpected_migration_divergence", fmt.Sprintf("subject %q (role=%s) diverged from YAML 1.2 Core on case %q", subj.Name, subj.Role, pc.CaseID))
	} else {
		report.Correctness.Passed++
	}
}

func updateAxisVerdicts(report *model.VerificationReport, hasContainment bool) {
	switch {
	case report.Correctness.Failed > 0:
		report.Correctness.Verdict = "fail"
	case report.Correctness.Passed > 0:
		report.Correctness.Verdict = "pass"
	case report.Correctness.Unsupported > 0:
		report.Correctness.Verdict = "unsupported"
	default:
		report.Correctness.Verdict = "inconclusive"
	}

	// The containment verdict names the most severe outcome observed. It is
	// refused_bounded only when a bounded refusal was observed, within_budget
	// only when observations were checked against a budget without a breach,
	// and inconclusive when containment was in scope but nothing was observed.
	// A budget left unmeasured makes the verdict inconclusive unless a failure
	// outranks it: a positive verdict needs evidence for every budget checked.
	switch {
	case report.Containment.OOMKilled > 0:
		report.Containment.Verdict = "oom_killed"
	case report.Containment.CrashSignal > 0:
		report.Containment.Verdict = "crash_signal"
	case report.Containment.ProtocolError > 0:
		report.Containment.Verdict = "protocol_error"
	case report.Containment.TimeoutExceeded > 0:
		report.Containment.Verdict = "timeout_exceeded"
	case report.Containment.AmplificationExceeded > 0:
		report.Containment.Verdict = "amplification_exceeded"
	case report.Containment.BudgetUnmeasured > 0:
		report.Containment.Verdict = "inconclusive"
	case report.Containment.RefusedBounded > 0:
		report.Containment.Verdict = "refused_bounded"
	case report.Containment.WithinBudget > 0:
		report.Containment.Verdict = "within_budget"
	case hasContainment:
		report.Containment.Verdict = "inconclusive"
	default:
		report.Containment.Verdict = "not_applicable"
	}

	// The run passes only if correctness passed; a run with no passing or
	// failing case is inconclusive.
	switch {
	case len(report.Findings) > 0 || report.Correctness.Verdict == "fail":
		report.Verdict = "fail"
	case report.Correctness.Verdict == "pass":
		report.Verdict = "pass"
	default:
		report.Verdict = "inconclusive"
	}
}

func computeSubjectTelemetry(subj model.SubjectMetadata, obsList []model.Observation) model.SubjectTelemetry {
	t := model.SubjectTelemetry{
		Subject: subj.Name,
		Role:    subj.Role,
		Cases:   len(obsList),
	}
	if len(obsList) == 0 {
		return t
	}
	durations := make([]int64, 0, len(obsList))
	for _, obs := range obsList {
		t.TotalInputBytes += obs.InputBytes
		t.TotalDurationNs += obs.DurationNs
		durations = append(durations, obs.DurationNs)
		if obs.PeakRSSBytes != nil && (t.PeakRSSBytes == nil || *obs.PeakRSSBytes > *t.PeakRSSBytes) {
			v := *obs.PeakRSSBytes
			t.PeakRSSBytes = &v
		}
		outBytes, exact, known := outputSize(obs)
		switch {
		case exact:
			ratio := amplificationRatio(obs.InputBytes, outBytes)
			if t.MaxAmplificationRatio == nil || ratio > *t.MaxAmplificationRatio {
				t.MaxAmplificationRatio = &ratio
			}
		case known:
			bound := amplificationLowerBound(obs.InputBytes, outBytes)
			if t.MaxAmplificationRatioLowerBound == nil || bound > *t.MaxAmplificationRatioLowerBound {
				t.MaxAmplificationRatioLowerBound = &bound
			}
		}
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	t.P50Ns = percentile(durations, 0.50)
	t.P95Ns = percentile(durations, 0.95)
	t.P99Ns = percentile(durations, 0.99)

	if t.TotalDurationNs > 0 {
		seconds := float64(t.TotalDurationNs) / 1e9
		t.DocsPerS = roundMetric(float64(len(obsList)) / seconds)
		mib := float64(t.TotalInputBytes) / (1024.0 * 1024.0)
		t.ThroughputMiBPerS = roundMetric(mib / seconds)
	}
	if t.MaxAmplificationRatio != nil {
		r := roundMetric(*t.MaxAmplificationRatio)
		t.MaxAmplificationRatio = &r
	}
	return t
}

// amplificationLowerBound is the amplification ratio for an output size known
// only as a lower bound, rounded down to three decimal places, so that the
// reported bound never exceeds the actual ratio. The truncation is exact
// (output*1000/input in integers). The nearest float64 to that value, and the
// decimal text the report JSON and the summary print for it, can still lie
// above the actual ratio for very large sizes, so the result steps down to
// the next smaller float until the float and both renderings are at most the
// actual ratio.
func amplificationLowerBound(inputBytes, outputBytes int64) float64 {
	denom := inputBytes
	if denom <= 0 {
		denom = 1
	}
	actual := new(big.Rat).SetFrac(big.NewInt(outputBytes), big.NewInt(denom))
	q := new(big.Int).Mul(big.NewInt(outputBytes), big.NewInt(1000))
	q.Quo(q, big.NewInt(denom))
	bound, _ := new(big.Rat).SetFrac(q, big.NewInt(1000)).Float64()
	// The nearest float is within half a unit of the truncated value, so a
	// few steps suffice; the cap only keeps the loop total.
	for step := 0; bound > 0 && !renderedAtMost(bound, actual); step++ {
		if step == 64 {
			return 0
		}
		bound = math.Nextafter(bound, 0)
	}
	return bound
}

// renderedAtMost reports whether v, its JSON encoding and its summary cell
// all denote a value no greater than limit.
func renderedAtMost(v float64, limit *big.Rat) bool {
	exact := new(big.Rat)
	if exact.SetFloat64(v) == nil || exact.Cmp(limit) > 0 {
		return false
	}
	encoded, err := json.Marshal(v)
	if err != nil {
		return false
	}
	for _, text := range []string{string(encoded), ratioCell(&v)} {
		r, ok := new(big.Rat).SetString(text)
		if !ok || r.Cmp(limit) > 0 {
			return false
		}
	}
	return true
}

func percentile(sorted []int64, q float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(q*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// wallExceeded reports whether durationNs exceeds maxWallMs milliseconds. A
// budget too large to express in nanoseconds cannot be exceeded.
func wallExceeded(durationNs, maxWallMs int64) bool {
	if maxWallMs > math.MaxInt64/1_000_000 {
		return false
	}
	return durationNs > maxWallMs*1_000_000
}

func amplificationRatio(inputBytes, outputBytes int64) float64 {
	if outputBytes <= 0 {
		return 0
	}
	denom := inputBytes
	if denom <= 0 {
		denom = 1
	}
	return float64(outputBytes) / float64(denom)
}

func roundMetric(v float64) float64 {
	return math.Round(v*1000) / 1000
}

func finalizeReport(report *model.VerificationReport) (*model.VerificationReport, error) {
	raw, err := json.Marshal(report)
	if err != nil {
		return nil, fmt.Errorf("marshal verification report: %w", err)
	}
	reg, err := contracts.Registry()
	if err != nil {
		return nil, err
	}
	reportC, err := reg.Resolve(report.Contract)
	if err != nil {
		return nil, err
	}
	if err := reportC.Check("verification-report.schema.json", raw); err != nil {
		return nil, fmt.Errorf("internal error: verification report failed schema validation: %w", err)
	}
	return report, nil
}

// parseCases decodes cases.ndjson strictly under the pack contract's case
// schema and refuses repeated case ids.
func parseCases(packC *contract.Contract, data []byte) ([]model.PackCase, error) {
	trimmed := bytes.TrimRight(data, "\r\n")
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("cases.ndjson is empty")
	}
	lines := bytes.Split(trimmed, []byte{'\n'})
	cases := make([]model.PackCase, 0, len(lines))
	seen := make(map[string]struct{}, len(lines))
	for i, line := range lines {
		var c model.PackCase
		if err := packC.Decode("case.schema.json", line, &c); err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		if _, dup := seen[c.CaseID]; dup {
			return nil, fmt.Errorf("line %d: duplicate case_id %q", i+1, c.CaseID)
		}
		seen[c.CaseID] = struct{}{}
		cases = append(cases, c)
	}
	return cases, nil
}

// readPackFile reads each file listed in pack.json; tests replace it to
// count reads.
var readPackFile = readRegularFile

func readRegularFile(root *os.Root, relPath string) ([]byte, error) {
	f, err := root.Open(relPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file (mode %s)", relPath, info.Mode().String())
	}
	return io.ReadAll(f)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// outputSize is the output size an observation establishes. A recorded
// output_bytes at least as large as any retained canonical value is exact. A
// retained canonical value is output the subject returned, so when
// output_bytes is null or smaller, the value's length is only a lower bound on
// the size: known but not exact. Without either, the size is unknown.
func outputSize(obs model.Observation) (size int64, exact, known bool) {
	retained := int64(len(obs.CanonicalValue))
	if obs.OutputBytes != nil && *obs.OutputBytes >= retained {
		return *obs.OutputBytes, true, true
	}
	if obs.CanonicalValue != "" {
		return retained, false, true
	}
	return 0, false, false
}
