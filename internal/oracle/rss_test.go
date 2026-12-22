package oracle

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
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
	retained := model.Observation{InputBytes: 4, DurationNs: 1000, CanonicalValue: strings.Repeat("v", 20)}
	exact := model.Observation{InputBytes: 4, DurationNs: 1000, OutputBytes: int64Ptr(8)}
	for name, tc := range map[string]struct {
		obs          []model.Observation
		exact, bound *float64
	}{
		"retained, output_bytes null": {obs: []model.Observation{withOutput(retained, nil)}, bound: float64Ptr(5)},
		"retained, output_bytes 0":    {obs: []model.Observation{withOutput(retained, int64Ptr(0))}, bound: float64Ptr(5)},
		"retained, output_bytes 19":   {obs: []model.Observation{withOutput(retained, int64Ptr(19))}, bound: float64Ptr(5)},
		"retained, output_bytes 20":   {obs: []model.Observation{withOutput(retained, int64Ptr(20))}, exact: float64Ptr(5)},
		"retained, output_bytes 64":   {obs: []model.Observation{withOutput(retained, int64Ptr(64))}, exact: float64Ptr(16)},
		"bound above exact":           {obs: []model.Observation{exact, withOutput(retained, nil)}, exact: float64Ptr(2), bound: float64Ptr(5)},
		"bound below exact":           {obs: []model.Observation{withOutput(retained, nil), withOutput(exact, int64Ptr(40))}, exact: float64Ptr(10), bound: float64Ptr(5)},
		"unmeasured beside a bound":   {obs: []model.Observation{o(nil), withOutput(retained, nil)}, bound: float64Ptr(5)},
		"exact rounds to nearest":     {obs: []model.Observation{{InputBytes: 3, OutputBytes: int64Ptr(20)}}, exact: float64Ptr(6.667)},
		"bound rounds down":           {obs: []model.Observation{{InputBytes: 3, CanonicalValue: strings.Repeat("v", 20)}}, bound: float64Ptr(6.666)},
		"tiny bound rounds to zero":   {obs: []model.Observation{{InputBytes: 2000, CanonicalValue: "v"}}, bound: float64Ptr(0)},
		"larger bound second":         {obs: []model.Observation{{InputBytes: 4, CanonicalValue: "vv"}, {InputBytes: 4, CanonicalValue: strings.Repeat("v", 20)}, {InputBytes: 4, CanonicalValue: "v"}}, bound: float64Ptr(5)},
	} {
		got := computeSubjectTelemetry(subj, tc.obs)
		if !sameRatio(got.MaxAmplificationRatio, tc.exact) || !sameRatio(got.MaxAmplificationRatioLowerBound, tc.bound) {
			t.Errorf("%s: ratio %v, lower bound %v; want %v, %v", name, ratioString(got.MaxAmplificationRatio), ratioString(got.MaxAmplificationRatioLowerBound), ratioString(tc.exact), ratioString(tc.bound))
		}
	}
	report := model.VerificationReport{Telemetry: []model.SubjectTelemetry{{Subject: "a", Role: "target"}}}
	if md := SummarizeMarkdown(report); !strings.Contains(md, "| n/a | n/a | n/a |") {
		t.Errorf("summary does not show the three unmeasured cells:\n%s", md)
	}
	report.Telemetry[0].MaxAmplificationRatio = float64Ptr(2)
	report.Telemetry[0].MaxAmplificationRatioLowerBound = float64Ptr(5)
	if md := SummarizeMarkdown(report); !strings.Contains(md, "| 2.000 | 5.000 |") {
		t.Errorf("summary does not show the exact ratio and its lower bound apart:\n%s", md)
	}
}

func withOutput(obs model.Observation, out *int64) model.Observation {
	obs.OutputBytes = out
	return obs
}

func float64Ptr(v float64) *float64 { return &v }

func sameRatio(a, b *float64) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func ratioString(v *float64) string {
	if v == nil {
		return "nil"
	}
	return fmt.Sprint(*v)
}

// TestAmplificationLowerBoundNeverExceedsTheRatio checks that a reported lower
// bound is never above the actual ratio of a compatible output.
func TestAmplificationLowerBoundNeverExceedsTheRatio(t *testing.T) {
	check := func(in, out int64) {
		t.Helper()
		bound := amplificationLowerBound(in, out)
		denom := in
		if denom <= 0 {
			denom = 1
		}
		actual := new(big.Rat).SetFrac(big.NewInt(out), big.NewInt(denom))
		encoded, err := json.Marshal(bound)
		if err != nil {
			t.Fatal(err)
		}
		if new(big.Rat).SetFloat64(bound).Cmp(actual) > 0 {
			t.Fatalf("input %d, output %d: bound %v is above the actual ratio %s", in, out, bound, actual.RatString())
		}
		for _, text := range []string{strconv.FormatFloat(bound, 'g', -1, 64), string(encoded), ratioCell(&bound)} {
			r, ok := new(big.Rat).SetString(text)
			if !ok || r.Cmp(actual) > 0 {
				t.Fatalf("input %d, output %d: bound renders as %s, above the actual ratio %s", in, out, text, actual.RatString())
			}
		}
		// Within the float's precision, the bound is the actual ratio
		// truncated to three places, not merely some smaller value.
		// However large the sizes, the bound stays close to the ratio (the
		// step-down cap is never what produces it).
		if f, _ := actual.Float64(); bound < f*(1-1e-12)-0.001 {
			t.Fatalf("input %d, output %d: bound %v far below the actual ratio %v", in, out, bound, f)
		}
		if out < 1<<40 {
			floor := new(big.Rat).SetFrac(new(big.Int).Quo(new(big.Int).Mul(big.NewInt(out), big.NewInt(1000)), big.NewInt(denom)), big.NewInt(1000))
			if f, _ := floor.Float64(); math.Abs(f-bound) > 1e-9*math.Max(1, f) {
				t.Fatalf("input %d, output %d: bound %v, want %v", in, out, bound, f)
			}
		}
	}
	for in := int64(-1); in <= 3000; in += 7 {
		for _, out := range []int64{0, 1, 2, 3, 7, 19, 20, 999, 1000, 1001, 65536, 1 << 40} {
			check(in, out)
		}
	}
	const max = int64(math.MaxInt64)
	for _, in := range []int64{-5, 0, 1, 2, 3, 7, 1000, 1001, 999_999, 1 << 20} {
		for _, out := range []int64{1<<53 - 14, 1<<53 - 1, 1 << 53, 1<<53 + 1, 9007199254740978, 9007199254740993, max/1000 - 1, max / 1000, max/1000 + 1, max - 1, max} {
			check(in, out)
		}
	}
	// Sizes where only some renderings exceed the ratio: the nearest float
	// itself (the first three), the shortest JSON decimal of an otherwise
	// conservative float (the next two), a float above the truncated value
	// by more than half a thousandth (the next), and the summary cell alone,
	// where the shortest JSON decimal has two places but "%.3f" rounds up
	// (the last).
	for _, c := range [][2]int64{
		{4644, 144115188076650612}, {1425, 9007199255223796}, {3719, 9007199254974857},
		{4079, 2601737961087659062}, {1830, 144115188076678888},
		{1000000, 8796093022208001990}, {100000, 1759218604441601172},
	} {
		check(c[0], c[1])
	}
}
