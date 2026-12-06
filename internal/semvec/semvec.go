// Package semvec loads the semantic vectors of a contract revision for the
// tests that replay them. It is imported only by tests.
package semvec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	contracts "github.com/3leaps/docpresser/schemas/docpresser"
	"github.com/3leaps/docpresser/schemas/docpresser/contract"
)

// BootstrapEnv, set to 1, makes a vector test record the current behavior as
// each vector's want and rewrite the vector file instead of comparing. The
// test then fails, so a bootstrap run is never a passing run; the wants are
// reviewed and the pinned digest updated by hand.
const BootstrapEnv = "DOCPRESSER_BOOTSTRAP_SEMANTICS"

// Bootstrapping reports whether vector tests record instead of compare.
func Bootstrapping() bool { return os.Getenv(BootstrapEnv) == "1" }

// Load decodes the vectors of id into v, refusing unknown members. Normally it
// reads the embedded file through its pin; while bootstrapping it reads the
// source file, whose digest is expected to differ.
func Load(t testing.TB, id contract.ID, v any) {
	t.Helper()
	var data []byte
	var err error
	if Bootstrapping() {
		data, err = os.ReadFile(sourcePath(t, id)) // #nosec G304 -- fixed path in this module
	} else {
		data, err = contracts.SemanticVectors(id)
	}
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("%s vectors: %v", id, err)
	}
	if dec.More() {
		t.Fatalf("%s vectors: data after the value", id)
	}
}

// Write records v as the vector file of id, as ASCII-only indented JSON, and
// fails the test.
func Write(t testing.TB, id contract.ID, v any) {
	t.Helper()
	data, err := Marshal(v, "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sourcePath(t, id), data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Errorf("rewrote %s vectors from current behavior; review them and update the pinned digest", id)
}

// Marshal encodes v without HTML escaping and with every non-ASCII rune
// escaped, so a vector's bytes are visible in review. An empty indent gives
// compact output.
func Marshal(v any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := make([]byte, 0, buf.Len())
	for _, r := range buf.String() {
		switch {
		case r < 0x80:
			out = utf8.AppendRune(out, r)
		case r > 0xFFFF:
			hi, lo := utf16.EncodeRune(r)
			out = fmt.Appendf(out, `\u%04x\u%04x`, hi, lo)
		default:
			out = fmt.Appendf(out, `\u%04x`, r)
		}
	}
	if indent == "" {
		out = bytes.TrimSuffix(out, []byte("\n"))
	}
	return out, nil
}

// Equal reports whether got encodes to the same compact JSON as want.
func Equal(got any, want json.RawMessage) (bool, string, error) {
	g, err := Marshal(got, "")
	if err != nil {
		return false, "", err
	}
	var w bytes.Buffer
	if err := json.Compact(&w, want); err != nil {
		return false, "", err
	}
	return bytes.Equal(g, w.Bytes()), string(g), nil
}

func sourcePath(t testing.TB, id contract.ID) string {
	t.Helper()
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the semvec source")
	}
	return filepath.Join(filepath.Dir(self), "..", "..", "schemas", "docpresser", "semantics",
		fmt.Sprintf("%s-%d.json", id.Component, id.Revision))
}
