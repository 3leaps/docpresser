package pack

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/3leaps/docpresser/internal/model"
)

func TestWriteAndLoadPack_DetectsTampering(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "pack")
	raw := []byte("key: value\n")
	inputRel := "inputs/yaml/sample.yaml"

	cases := []model.PackCase{
		{
			CaseID:      "test.yaml.sample",
			Format:      "yaml",
			Axis:        "correctness",
			Profile:     "smoke",
			Operation:   "load_value",
			InputPath:   inputRel,
			InputSHA256: sha256Hex(raw),
			InputBytes:  int64(len(raw)),
			Expected: model.CaseExpectation{
				Outcome:        "accept",
				CanonicalValue: `[{"documents":[{"entries":[[{"t":"str","v":"key"},{"t":"str","v":"value"}]],"t":"map"}]}]`,
				OutputSHA256:   sha256Hex([]byte(`[{"documents":[{"entries":[[{"t":"str","v":"key"},{"t":"str","v":"value"}]],"t":"map"}]}]`)),
			},
		},
	}

	written, err := WritePack(outDir, model.Pack{
		PackKind:     "synthetic",
		FormatFamily: "yaml",
		Tier:         "smoke",
		Scenario:     "unit-test",
		Generator:    model.Generator,
		Seed:         "42",
		Scale:        "small",
	}, cases, map[string][]byte{inputRel: raw})
	if err != nil {
		t.Fatalf("WritePack failed: %v", err)
	}

	loaded, err := LoadAndValidatePack(outDir)
	if err != nil {
		t.Fatalf("LoadAndValidatePack failed: %v", err)
	}
	if loaded.PackSHA256 != written.PackSHA256 {
		t.Fatalf("PackSHA256 = %s, want %s", loaded.PackSHA256, written.PackSHA256)
	}

	// Tamper with input file and verify LoadAndValidatePack fails
	if err := os.WriteFile(filepath.Join(outDir, inputRel), []byte("key: tampered\n"), 0o600); err != nil {
		t.Fatalf("tamper input: %v", err)
	}
	if _, err := LoadAndValidatePack(outDir); err == nil {
		t.Fatal("LoadAndValidatePack succeeded on tampered input file")
	}
}

// corpusFixture writes a minimal structcorpus checkout holding one static
// case and returns its directory. When commit is true it is committed to a
// fresh git repository.
func corpusFixture(t *testing.T, execution string, commit bool) string {
	t.Helper()
	corpusDir := filepath.Join(t.TempDir(), "structcorpus")
	if err := os.MkdirAll(filepath.Join(corpusDir, "manifests"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(corpusDir, "fixtures", "yaml"), 0o750); err != nil {
		t.Fatal(err)
	}
	fixtureBytes := []byte("a: 1\n")
	fixtureSHA := sha256Hex(fixtureBytes)
	if err := os.WriteFile(filepath.Join(corpusDir, "fixtures", "yaml", "simple.yaml"), fixtureBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	caseLine := `{"schema_version":"case/v1","id":"yaml.smoke.simple","format":"yaml","category":"scalar-resolution","execution":` + execution + `,"input":{"path":"fixtures/yaml/simple.yaml","bytes":5,"sha256":"` + fixtureSHA + `"},"expectations":{"value":[{"profile":"yamlprims-core","profile_revision":3,"documents":[{"t":"map","entries":[[{"t":"str","v":"a"},{"t":"int","v":"1"}]]}]}]},"review":{"rationale":"Simple smoke fixture"}}` + "\n"
	if err := os.WriteFile(filepath.Join(corpusDir, "manifests", "cases.jsonl"), []byte(caseLine), 0o600); err != nil {
		t.Fatal(err)
	}
	if commit {
		gitRun(t, corpusDir, "init", "-q")
		gitRun(t, corpusDir, "add", "-A")
		gitRun(t, corpusDir, "commit", "-q", "-m", "fixture")
	}
	return corpusDir
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	base := []string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}
	cmd := exec.Command("git", append(base, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

const smokeExecution = `{"tier":"smoke","hazards":[]}`

func TestBindCorpus_MinimalFixture(t *testing.T) {
	corpusDir := corpusFixture(t, smokeExecution, true)
	head := gitRun(t, corpusDir, "rev-parse", "HEAD")

	outDir := filepath.Join(t.TempDir(), "bound-pack")
	loaded, err := BindCorpus(context.Background(), corpusDir, "smoke", outDir)
	if err != nil {
		t.Fatalf("BindCorpus failed: %v", err)
	}
	if loaded.Pack.CaseCount != 1 {
		t.Fatalf("CaseCount = %d, want 1", loaded.Pack.CaseCount)
	}
	if loaded.Pack.CorpusCommit != head {
		t.Fatalf("CorpusCommit = %q, want checkout HEAD %q", loaded.Pack.CorpusCommit, head)
	}
	if _, err := LoadAndValidatePack(outDir); err != nil {
		t.Fatalf("LoadAndValidatePack on bound pack failed: %v", err)
	}
}

// TestBindCorpus_RequiresCleanCommittedCheckout shows a pack never records a
// commit whose files it did not read.
func TestBindCorpus_RequiresCleanCommittedCheckout(t *testing.T) {
	type corpusCase struct {
		setup func(t *testing.T) string
		want  string
	}
	cases := map[string]corpusCase{
		"not a git checkout": {want: "is not a git checkout", setup: func(t *testing.T) string {
			return corpusFixture(t, smokeExecution, false)
		}},
		"untracked file": {want: "uncommitted changes", setup: func(t *testing.T) string {
			dir := corpusFixture(t, smokeExecution, true)
			if err := os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
		"modified fixture": {want: "uncommitted changes", setup: func(t *testing.T) string {
			dir := corpusFixture(t, smokeExecution, true)
			if err := os.WriteFile(filepath.Join(dir, "fixtures", "yaml", "simple.yaml"), []byte("a: 2\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
		"staged change": {want: "uncommitted changes", setup: func(t *testing.T) string {
			dir := corpusFixture(t, smokeExecution, true)
			if err := os.WriteFile(filepath.Join(dir, "staged.txt"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			gitRun(t, dir, "add", "staged.txt")
			return dir
		}},
		"subdirectory of another repository": {want: "is not the top of its git work tree", setup: func(t *testing.T) string {
			outer := t.TempDir()
			gitRun(t, outer, "init", "-q")
			inner := corpusFixture(t, smokeExecution, false)
			dst := filepath.Join(outer, "structcorpus")
			if err := os.Rename(inner, dst); err != nil {
				t.Fatal(err)
			}
			gitRun(t, outer, "add", "-A")
			gitRun(t, outer, "commit", "-q", "-m", "outer")
			return dst
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := c.setup(t)
			want := c.want
			// A temporary directory inside an enclosing checkout is a
			// subdirectory of that repository, which is refused with the
			// subdirectory message; outside any checkout it is not a checkout.
			if name == "not a git checkout" {
				if top, err := corpusGitOutput(context.Background(), dir, "rev-parse", "--show-toplevel"); err == nil {
					t.Logf("temporary directory is inside the checkout %s", top)
					want = "is not the top of its git work tree"
				}
			}
			_, err := BindCorpus(context.Background(), dir, "smoke", filepath.Join(t.TempDir(), "out"))
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("BindCorpus(%s) error = %v, want %q", name, err, want)
			}
		})
	}
}

// TestBindCorpus_MapsStructcorpusBudgets checks the structcorpus budget field
// names bind to pack budgets and that a renamed field fails the bind.
func TestBindCorpus_MapsStructcorpusBudgets(t *testing.T) {
	execution := `{"tier":"smoke","hazards":["alias-expansion"],"budgets":{"wall_ms":2000,"memory_bytes":536870912,"output_bytes":65536}}`
	// A smoke-tier case with a limit-free expectation binds on the
	// correctness axis, so its declared budgets are carried exactly.
	dir := corpusFixture(t, execution, true)
	loaded, err := BindCorpus(context.Background(), dir, "smoke", filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatalf("BindCorpus: %v", err)
	}
	got := loaded.Cases[0].Budgets
	want := model.CaseBudgets{MaxWallMs: 2000, MaxRSSBytes: 536870912, MaxOutputBytes: 65536}
	if got == nil || *got != want {
		t.Fatalf("budgets = %+v, want %+v", got, want)
	}

	for name, c := range map[string]struct{ execution, want string }{
		"old field names":   {`{"tier":"smoke","hazards":[],"budgets":{"max_wall_ms":2000}}`, `unknown field "max_wall_ms"`},
		"unknown field":     {`{"tier":"smoke","hazards":[],"budgets":{"wall_ms":2000,"cpu_ms":5}}`, `unknown field "cpu_ms"`},
		"empty object":      {`{"tier":"smoke","hazards":[],"budgets":{}}`, "no budget declared"},
		"null object":       {`{"tier":"smoke","hazards":[],"budgets":null}`, "null is not a budget object"},
		"zero beside valid": {`{"tier":"smoke","hazards":[],"budgets":{"wall_ms":0,"output_bytes":65536}}`, "wall_ms: 0 is not a positive integer"},
		"negative":          {`{"tier":"smoke","hazards":[],"budgets":{"memory_bytes":-1,"wall_ms":5}}`, "memory_bytes: -1 is not a positive integer"},
		"null field":        {`{"tier":"smoke","hazards":[],"budgets":{"output_bytes":null,"wall_ms":5}}`, "output_bytes: null is not an integer"},
		"fraction":          {`{"tier":"smoke","hazards":[],"budgets":{"wall_ms":1.5}}`, "wall_ms: 1.5 is not a positive integer"},
		"string":            {`{"tier":"smoke","hazards":[],"budgets":{"wall_ms":"5"}}`, `wall_ms: "5" is not an integer`},
	} {
		t.Run(name, func(t *testing.T) {
			dir := corpusFixture(t, c.execution, true)
			_, err := BindCorpus(context.Background(), dir, "smoke", filepath.Join(t.TempDir(), "out"))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("BindCorpus error = %v, want %q", err, c.want)
			}
		})
	}
}

func TestBindBudgets_ContainmentDefaults(t *testing.T) {
	partial := &structcorpusBudgets{WallMs: 2000, OutputBytes: 65536}
	got := bindBudgets(partial, "containment")
	want := model.CaseBudgets{MaxWallMs: 2000, MaxRSSBytes: defaultContainmentBudgets.MaxRSSBytes, MaxOutputBytes: 65536, MaxAmplificationRatio: 64.0}
	if *got != want {
		t.Fatalf("containment budgets = %+v, want %+v", *got, want)
	}
	if got := bindBudgets(nil, "containment"); *got != defaultContainmentBudgets {
		t.Fatalf("undeclared containment budgets = %+v", *got)
	}
	if got := bindBudgets(nil, "correctness"); got != nil {
		t.Fatalf("undeclared correctness budgets = %+v, want nil", *got)
	}
}

// TestBindCorpus_BindsCommittedBytesOnly shows the pack holds the commit's
// bytes even when the working tree hides changes from git status.
func TestBindCorpus_BindsCommittedBytesOnly(t *testing.T) {
	t.Run("assume-unchanged edit", func(t *testing.T) {
		dir := corpusFixture(t, smokeExecution, true)
		gitRun(t, dir, "update-index", "--assume-unchanged", "fixtures/yaml/simple.yaml")
		if err := os.WriteFile(filepath.Join(dir, "fixtures", "yaml", "simple.yaml"), []byte("a: 9\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if st := gitRun(t, dir, "status", "--porcelain", "--untracked-files=all"); st != "" {
			t.Fatalf("precondition: status not clean: %q", st)
		}
		out := filepath.Join(t.TempDir(), "out")
		loaded, err := BindCorpus(context.Background(), dir, "smoke", out)
		if err != nil {
			t.Fatalf("BindCorpus: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(loaded.Cases[0].InputPath)))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "a: 1\n" {
			t.Fatalf("bound input %q, want the committed bytes", got)
		}
	})
	t.Run("ignored source", func(t *testing.T) {
		dir := corpusFixture(t, smokeExecution, false)
		// The manifest names an input that is ignored and never committed.
		if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("fixtures/yaml/simple.yaml\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitRun(t, dir, "init", "-q")
		gitRun(t, dir, "add", "-A")
		gitRun(t, dir, "commit", "-q", "-m", "fixture")
		_, err := BindCorpus(context.Background(), dir, "smoke", filepath.Join(t.TempDir(), "out"))
		if err == nil || !strings.Contains(err.Error(), "read static fixture") {
			t.Fatalf("BindCorpus error = %v, want the uncommitted input to be missing", err)
		}
	})
	t.Run("symlink in commit", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink creation needs privileges on Windows")
		}
		dir := corpusFixture(t, smokeExecution, false)
		if err := os.Symlink("simple.yaml", filepath.Join(dir, "fixtures", "yaml", "link.yaml")); err != nil {
			t.Fatal(err)
		}
		gitRun(t, dir, "init", "-q")
		gitRun(t, dir, "add", "-A")
		gitRun(t, dir, "commit", "-q", "-m", "fixture")
		_, err := BindCorpus(context.Background(), dir, "smoke", filepath.Join(t.TempDir(), "out"))
		if err == nil || !strings.Contains(err.Error(), "is not a regular file") {
			t.Fatalf("BindCorpus error = %v, want symlink refused", err)
		}
	})
}

// TestBindCorpus_IgnoresGitRedirection shows GIT_DIR and GIT_WORK_TREE
// cannot make the checks inspect another repository.
func TestBindCorpus_IgnoresGitRedirection(t *testing.T) {
	corpus := corpusFixture(t, smokeExecution, true)
	head := gitRun(t, corpus, "rev-parse", "HEAD")
	other := t.TempDir()
	gitRun(t, other, "init", "-q")
	if err := os.WriteFile(filepath.Join(other, "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, other, "add", "-A")
	gitRun(t, other, "commit", "-q", "-m", "other")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))

	loaded, err := BindCorpus(context.Background(), corpus, "smoke", filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatalf("BindCorpus: %v", err)
	}
	if loaded.Pack.CorpusCommit != head {
		t.Fatalf("CorpusCommit = %s, want corpus HEAD %s", loaded.Pack.CorpusCommit, head)
	}
}

// TestBindCorpus_IgnoresReplacementObjects shows refs/replace cannot
// substitute the bytes bound for the recorded commit.
func TestBindCorpus_IgnoresReplacementObjects(t *testing.T) {
	t.Run("paired manifest and input blobs", func(t *testing.T) {
		dir := corpusFixture(t, smokeExecution, true)
		origFixture := gitRun(t, dir, "rev-parse", "HEAD:fixtures/yaml/simple.yaml")
		origManifest := gitRun(t, dir, "rev-parse", "HEAD:manifests/cases.jsonl")
		// A replacement pair whose manifest digest matches its fixture.
		alt := []byte("a: 2\n")
		altFixturePath := filepath.Join(t.TempDir(), "alt.yaml")
		if err := os.WriteFile(altFixturePath, alt, 0o600); err != nil {
			t.Fatal(err)
		}
		manifest, err := os.ReadFile(filepath.Join(dir, "manifests", "cases.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		altManifest := strings.Replace(string(manifest), sha256Hex([]byte("a: 1\n")), sha256Hex(alt), 1)
		altManifestPath := filepath.Join(t.TempDir(), "alt.jsonl")
		if err := os.WriteFile(altManifestPath, []byte(altManifest), 0o600); err != nil {
			t.Fatal(err)
		}
		newFixture := gitRun(t, dir, "hash-object", "-w", altFixturePath)
		newManifest := gitRun(t, dir, "hash-object", "-w", altManifestPath)
		gitRun(t, dir, "replace", origFixture, newFixture)
		gitRun(t, dir, "replace", origManifest, newManifest)

		out := filepath.Join(t.TempDir(), "out")
		loaded, err := BindCorpus(context.Background(), dir, "smoke", out)
		if err != nil {
			t.Fatalf("BindCorpus: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(loaded.Cases[0].InputPath)))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "a: 1\n" {
			t.Fatalf("bound input %q, want the committed bytes", got)
		}
	})
	t.Run("replaced commit", func(t *testing.T) {
		dir := corpusFixture(t, smokeExecution, true)
		orig := gitRun(t, dir, "rev-parse", "HEAD")
		if err := os.WriteFile(filepath.Join(dir, "fixtures", "yaml", "simple.yaml"), []byte("a: 3\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitRun(t, dir, "commit", "-q", "-am", "other")
		other := gitRun(t, dir, "rev-parse", "HEAD")
		gitRun(t, dir, "reset", "-q", "--hard", orig)
		gitRun(t, dir, "replace", orig, other)

		loaded, err := BindCorpus(context.Background(), dir, "smoke", filepath.Join(t.TempDir(), "out"))
		if err != nil {
			t.Fatalf("BindCorpus: %v", err)
		}
		if loaded.Pack.CorpusCommit != orig || loaded.Cases[0].InputSHA256 != sha256Hex([]byte("a: 1\n")) {
			t.Fatalf("bound commit %s input %s, want original commit %s and its bytes", loaded.Pack.CorpusCommit, loaded.Cases[0].InputSHA256, orig)
		}
	})
}

func TestGitBlobIDMatchesGit(t *testing.T) {
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	for _, data := range [][]byte{nil, []byte("a: 1\n"), []byte("\x00\xff binary\n")} {
		path := filepath.Join(t.TempDir(), "blob")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		want := gitRun(t, dir, "hash-object", path)
		if got := gitBlobID(data, want); got != want {
			t.Fatalf("gitBlobID(%q) = %s, git says %s", data, got, want)
		}
	}
}

// TestExportCommitTree_FailsPromptlyOnWriteError shows a snapshot write
// failure returns an error instead of hanging on cat-file's pending output.
func TestExportCommitTree_FailsPromptlyOnWriteError(t *testing.T) {
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("first\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Far more than a pipe buffer remains after the first blob fails.
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<16)
	if err := os.WriteFile(filepath.Join(dir, "b.bin"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "fixture")
	commit := gitRun(t, dir, "rev-parse", "HEAD")

	dst := t.TempDir()
	// A directory where the first file belongs makes its write fail.
	if err := os.Mkdir(filepath.Join(dst, "a.txt"), 0o750); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- exportCommitTree(context.Background(), dir, commit, dst) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "write snapshot file a.txt") {
			t.Fatalf("exportCommitTree error = %v, want the a.txt write failure", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("exportCommitTree did not return after a write failure")
	}
}
