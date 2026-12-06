// Package semvec loads the semantic vectors of a contract revision for the
// tests that replay them. It is imported only by tests.
package semvec

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/3leaps/docpresser/schemas/docpresser/contract"
	"github.com/3leaps/docpresser/schemas/docpresser/semantics"
)

// BootstrapEnv, set to 1, makes a vector test record the current behavior as
// each vector's want and rewrite the vector file instead of comparing. The
// test then fails, so a bootstrap run is never a passing run; the wants are
// reviewed and the pinned digest updated by hand.
const BootstrapEnv = "DOCPRESSER_BOOTSTRAP_SEMANTICS"

// Bootstrapping reports whether vector tests record instead of compare.
func Bootstrapping() bool { return os.Getenv(BootstrapEnv) == "1" }

// File is a vector file: the contract revision it pins and its vectors.
type File[V any] struct {
	Contract string `json:"contract"`
	About    string `json:"about"`
	Vectors  []V    `json:"vectors"`
}

// Parse decodes a vector file of id. It refuses unknown members, data after
// the document, a file naming another contract, and a file with no vectors.
func Parse[V any](id contract.ID, data []byte) (*File[V], error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f File[V]
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s vectors: %w", id, err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s vectors: data after the document", id)
	}
	if f.Contract != id.String() {
		return nil, fmt.Errorf("%s vectors: file names contract %q", id, f.Contract)
	}
	if len(f.Vectors) == 0 {
		return nil, fmt.Errorf("%s vectors: no vectors", id)
	}
	return &f, nil
}

// Load reads and parses the vector file of id. Normally it reads the embedded
// file through its pin; while bootstrapping it reads the source file, whose
// digest is expected to differ.
func Load[V any](t testing.TB, id contract.ID) *File[V] {
	t.Helper()
	var data []byte
	var err error
	if Bootstrapping() {
		data, err = os.ReadFile(sourcePath(t, id)) // #nosec G304 -- fixed path in this module
	} else {
		data, err = semantics.Vectors(id)
	}
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse[V](id, data)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// Fill is the placeholder a vector's fill count expands.
const Fill = "@FILL@"

// Body returns the cases.ndjson bytes of a pack vector: the decoded hex when
// bytesHex is set (for bodies that are not valid UTF-8 and so cannot be a JSON
// string), otherwise ndjson with its fill expanded. A vector sets one or the
// other, and fill only with ndjson.
func Body(ndjson, bytesHex string, fill int) ([]byte, error) {
	if bytesHex == "" {
		s, err := Expand(ndjson, fill)
		return []byte(s), err
	}
	if ndjson != "" || fill != 0 {
		return nil, fmt.Errorf("a vector with bytes_hex sets no ndjson and no fill")
	}
	return hex.DecodeString(bytesHex)
}

// Expand replaces the single Fill placeholder in s with n bytes of 'x'. A
// vector with no fill (n == 0) must not contain the placeholder. Fill keeps
// records at size limits out of the committed file.
func Expand(s string, n int) (string, error) {
	switch c := strings.Count(s, Fill); {
	case n < 0:
		return "", fmt.Errorf("negative fill %d", n)
	case n == 0 && c != 0, n > 0 && c != 1:
		return "", fmt.Errorf("fill %d with %d placeholders", n, c)
	}
	return strings.Replace(s, Fill, strings.Repeat("x", n), 1), nil
}

// Write records f as the vector file of id, ASCII-only, one compact vector
// per line, and fails the test.
func Write[V any](t testing.TB, id contract.ID, f *File[V]) {
	t.Helper()
	data, err := Format(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sourcePath(t, id), data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Errorf("rewrote %s vectors from current behavior; review them and update the pinned digest", id)
}

// Format encodes a vector file with one compact vector per line.
func Format[V any](f *File[V]) ([]byte, error) {
	contractName, err := Marshal(f.Contract, "")
	if err != nil {
		return nil, err
	}
	about, err := Marshal(f.About, "")
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "{\n  \"contract\": %s,\n  \"about\": %s,\n  \"vectors\": [\n", contractName, about)
	for i, v := range f.Vectors {
		line, err := Marshal(v, "")
		if err != nil {
			return nil, err
		}
		b.WriteString("    ")
		b.Write(line)
		if i < len(f.Vectors)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("  ]\n}\n")
	return b.Bytes(), nil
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

// Outcome encodes got compactly, as a vector's want. For a vector with fill,
// a run of the filled bytes in the outcome (a decoded record holds it; a
// refusal does not) is written back as the placeholder so the want stays
// small. An outcome that already holds the placeholder is refused, so the
// written want is unambiguous.
func Outcome(got any, fill int) ([]byte, error) {
	b, err := Marshal(got, "")
	if err != nil || fill == 0 {
		return b, err
	}
	if bytes.Contains(b, []byte(Fill)) {
		return nil, fmt.Errorf("outcome holds the literal placeholder %s", Fill)
	}
	return bytes.Replace(b, []byte(strings.Repeat("x", fill)), []byte(Fill), 1), nil
}

// Equal reports whether got encodes to want with want's placeholder, if any,
// expanded to the fill. The comparison is made on the full bytes the reader
// produced, so a reader that returns the placeholder itself, or a run of
// another length, does not match.
func Equal(got any, want json.RawMessage, fill int) (bool, string, error) {
	g, err := Marshal(got, "")
	if err != nil {
		return false, "", err
	}
	var w bytes.Buffer
	if err := json.Compact(&w, want); err != nil {
		return false, "", err
	}
	expected := w.Bytes()
	if n := bytes.Count(expected, []byte(Fill)); n > 1 || (n == 1 && fill == 0) {
		return false, "", fmt.Errorf("want holds %d placeholders with fill %d", n, fill)
	} else if n == 1 {
		expected = bytes.Replace(expected, []byte(Fill), bytes.Repeat([]byte("x"), fill), 1)
	}
	ok := bytes.Equal(g, expected)
	shown := g
	if fill > 0 {
		shown = bytes.Replace(g, bytes.Repeat([]byte("x"), fill), []byte("<fill>"), 1)
	}
	return ok, string(shown), nil
}

func sourcePath(t testing.TB, id contract.ID) string {
	t.Helper()
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the semvec source")
	}
	return filepath.Join(filepath.Dir(self), "..", "..", "schemas", "docpresser", "semantics", semantics.Name(id))
}
