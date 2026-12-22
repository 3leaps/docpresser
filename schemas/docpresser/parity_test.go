package docpresser_test

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/3leaps/docpresser/internal/model"
	"github.com/3leaps/docpresser/internal/pack"
)

func casePattern(t *testing.T, field string) *regexp.Regexp {
	t.Helper()
	data, err := os.ReadFile("pack/1/case.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]struct {
			Pattern string `json:"pattern"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	return regexp.MustCompile(schema.Properties[field].Pattern)
}

// The nonblank pattern must accept a string exactly when strings.TrimSpace
// leaves something, as the Go case check requires.
func TestNonblankPatternMatchesTrimSpace(t *testing.T) {
	for _, field := range []string{"case_id", "profile"} {
		re := casePattern(t, field)
		for r := rune(0); r <= unicode.MaxRune; r++ {
			if !utf8.ValidRune(r) {
				continue
			}
			s := string(r)
			if got, want := re.MatchString(s), strings.TrimSpace(s) != ""; got != want {
				t.Fatalf("%s: U+%04X pattern=%v trimspace-nonblank=%v", field, r, got, want)
			}
		}
	}
}

// The input_path pattern and the Go rule agree on every path built from
// these characters, on every platform.
func TestInputPathPatternMatchesGoRule(t *testing.T) {
	re := casePattern(t, "input_path")
	alphabet := []string{"a", ".", "/", "\\"}
	var paths []string
	var grow func(prefix string, n int)
	grow = func(prefix string, n int) {
		paths = append(paths, prefix)
		if n == 0 {
			return
		}
		for _, c := range alphabet {
			grow(prefix+c, n-1)
		}
	}
	grow("", 6)
	base := model.PackCase{
		CaseID: "c", Format: "yaml", Axis: "correctness", Profile: "p", Operation: "load_value",
		InputSHA256: strings.Repeat("a", 64), Expected: model.CaseExpectation{Outcome: "accept"},
	}
	for _, tail := range paths {
		for _, p := range []string{"inputs/" + tail, "inputs" + tail, tail} {
			c := base
			c.InputPath = p
			goOK := pack.ValidateCase(c) == nil
			if schemaOK := re.MatchString(p); schemaOK != goOK {
				t.Fatalf("%q: schema=%v go=%v", p, schemaOK, goOK)
			}
		}
	}
}
