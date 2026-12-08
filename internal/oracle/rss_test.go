package oracle

import (
	"strings"
	"testing"

	"github.com/3leaps/docpresser/internal/model"
)

// TestTelemetryPeakRSSIgnoresUnmeasured checks that an unmeasured peak RSS is
// never reported as a measurement: with none measured the telemetry is nil,
// and otherwise it is the largest measured value.
func TestTelemetryPeakRSSIgnoresUnmeasured(t *testing.T) {
	subj := model.SubjectMetadata{Name: "t", Role: "target"}
	o := func(rss *int64) model.Observation {
		return model.Observation{InputBytes: 3, DurationNs: 1000, PeakRSSBytes: rss}
	}
	if got := computeSubjectTelemetry(subj, []model.Observation{o(nil), o(nil)}).PeakRSSBytes; got != nil {
		t.Fatalf("all unmeasured: PeakRSSBytes = %d, want nil", *got)
	}
	for name, obs := range map[string][]model.Observation{
		"unmeasured first": {o(nil), o(int64Ptr(5)), o(int64Ptr(7))},
		"unmeasured last":  {o(int64Ptr(7)), o(int64Ptr(5)), o(nil)},
		"zero then larger": {o(int64Ptr(0)), o(nil), o(int64Ptr(7))},
	} {
		got := computeSubjectTelemetry(subj, obs).PeakRSSBytes
		if got == nil || *got != 7 {
			t.Errorf("%s: PeakRSSBytes = %v, want 7", name, got)
		}
	}
	if got := computeSubjectTelemetry(subj, []model.Observation{o(int64Ptr(0))}).PeakRSSBytes; got == nil || *got != 0 {
		t.Fatalf("measured zero: PeakRSSBytes = %v, want 0", got)
	}
}

func TestSummaryShowsUnmeasuredPeakRSS(t *testing.T) {
	report := model.VerificationReport{Telemetry: []model.SubjectTelemetry{
		{Subject: "a", Role: "target"},
		{Subject: "b", Role: "baseline", PeakRSSBytes: int64Ptr(4096)},
	}}
	report.Containment.BudgetUnmeasured = 3
	md := SummarizeMarkdown(report)
	for _, want := range []string{"| `a` | `target` | 0 | 0.000 | 0.000 | 0 | 0 | 0 | n/a |", "| 4096 |", "| Budget Unmeasured |", "| 3 |"} {
		if !strings.Contains(md, want) {
			t.Errorf("summary lacks %q:\n%s", want, md)
		}
	}
}

// TestTelemetryAmplificationIgnoresUnmeasured checks that an unmeasured
// output size is never reported as a zero ratio.
func TestTelemetryAmplificationIgnoresUnmeasured(t *testing.T) {
	subj := model.SubjectMetadata{Name: "t", Role: "target"}
	o := func(out *int64) model.Observation {
		return model.Observation{InputBytes: 4, DurationNs: 1000, OutputBytes: out}
	}
	if got := computeSubjectTelemetry(subj, []model.Observation{o(nil), o(nil)}).MaxAmplificationRatio; got != nil {
		t.Fatalf("all unmeasured: ratio %v, want nil", *got)
	}
	for name, obs := range map[string][]model.Observation{
		"unmeasured first": {o(nil), o(int64Ptr(2)), o(int64Ptr(10))},
		"unmeasured last":  {o(int64Ptr(10)), o(int64Ptr(2)), o(nil)},
	} {
		got := computeSubjectTelemetry(subj, obs).MaxAmplificationRatio
		if got == nil || *got != 2.5 {
			t.Errorf("%s: ratio %v, want 2.5", name, got)
		}
	}
	if got := computeSubjectTelemetry(subj, []model.Observation{o(int64Ptr(0))}).MaxAmplificationRatio; got == nil || *got != 0 {
		t.Fatalf("measured zero output: ratio %v, want 0", got)
	}
	retained := model.Observation{InputBytes: 4, DurationNs: 1000, OutputBytes: int64Ptr(0), CanonicalValue: strings.Repeat("v", 20)}
	if got := computeSubjectTelemetry(subj, []model.Observation{retained}).MaxAmplificationRatio; got == nil || *got != 5 {
		t.Fatalf("retained value of 20 over input 4 with output_bytes 0: ratio %v, want 5", got)
	}
	retained.OutputBytes = nil
	if got := computeSubjectTelemetry(subj, []model.Observation{retained}).MaxAmplificationRatio; got == nil || *got != 5 {
		t.Fatalf("retained value of 20 over input 4 with output_bytes null: ratio %v, want 5", got)
	}
	report := model.VerificationReport{Telemetry: []model.SubjectTelemetry{{Subject: "a", Role: "target"}}}
	if md := SummarizeMarkdown(report); !strings.Contains(md, "| n/a | n/a |") {
		t.Errorf("summary does not show both unmeasured cells:\n%s", md)
	}
}
