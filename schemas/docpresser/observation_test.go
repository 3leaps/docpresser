package docpresser

import (
	"strings"
	"testing"
)

// TestObservationPeakRSSAvailability pins the observation/1 boundary for an
// unmeasured peak RSS: it is recorded as null, never omitted, and a measured
// value is a non-negative integer.
func TestObservationPeakRSSAvailability(t *testing.T) {
	c, err := reg(t).Lookup(ObservationV1)
	if err != nil {
		t.Fatal(err)
	}
	const base = `{"case_id":"c1","subject":"t","operation":"load_value","input_sha256":"` +
		"0000000000000000000000000000000000000000000000000000000000000000" +
		`","input_bytes":3,"status":"ok","duration_ns":1000,%s"exit_code":0}`
	for name, tc := range map[string]struct {
		rss string
		ok  bool
	}{
		"measured":          {`"peak_rss_bytes":1024,`, true},
		"measured zero":     {`"peak_rss_bytes":0,`, true},
		"unmeasured (null)": {`"peak_rss_bytes":null,`, true},
		"omitted":           {``, false},
		"negative":          {`"peak_rss_bytes":-1,`, false},
		"string":            {`"peak_rss_bytes":"1024",`, false},
		"fraction":          {`"peak_rss_bytes":1.5,`, false},
	} {
		doc := strings.Replace(base, "%s", tc.rss, 1)
		err := c.Check("observation.schema.json", []byte(doc))
		if (err == nil) != tc.ok {
			t.Errorf("%s: Check error %v, want ok=%v", name, err, tc.ok)
		}
	}
}
