package driver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3leaps/docpresser/internal/model"
	contracts "github.com/3leaps/docpresser/schemas/docpresser"
)

// requireDriverToolchains turns a missing toolchain, engine or failed driver
// build into a test failure instead of a skip. CI sets it where every
// toolchain is installed.
const requireDriverToolchains = "DOCPRESSER_REQUIRE_DRIVER_TOOLCHAINS"

type subjectDriver struct {
	name string
	// spec returns the NewClient specification (<name>=<command> [args]).
	spec func(t *testing.T, root string) string
}

func setupUnavailable(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv(requireDriverToolchains) == "1" {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

// toolOrSkip checks that name is on PATH and returns the bare name, which the
// driver client resolves through PATH. The resolved path may contain spaces
// (for example under C:\Program Files), which a subject specification cannot
// carry.
func toolOrSkip(t *testing.T, name string) string {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		setupUnavailable(t, "%s not found: %v", name, err)
	}
	return name
}

// jsHostNodeOrSkip skips on Windows, where the js-host driver refuses to run
// (its host supervision relies on POSIX process groups), and otherwise returns
// node as toolOrSkip does.
func jsHostNodeOrSkip(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the js-host driver does not run on Windows")
	}
	return toolOrSkip(t, "node")
}

// specOf joins a subject specification. NewClient splits the command on
// whitespace, so a field containing whitespace cannot be expressed.
func specOf(t *testing.T, name string, fields ...string) string {
	t.Helper()
	for _, f := range fields {
		if strings.ContainsAny(f, " \t\r\n") {
			setupUnavailable(t, "%s: path %q contains whitespace, which a subject specification cannot carry", name, f)
		}
	}
	return name + "=" + strings.Join(fields, " ")
}

func buildGoDriver(dir string) func(t *testing.T, root string) string {
	return func(t *testing.T, root string) string {
		t.Helper()
		bin := filepath.Join(t.TempDir(), dir)
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		cmd := exec.Command("go", "build", "-o", bin, ".")
		cmd.Dir = filepath.Join(root, "drivers", dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			setupUnavailable(t, "build %s: %v\n%s", dir, err, out)
		}
		return specOf(t, dir, bin)
	}
}

// buildRustDriver builds the Rust driver in drivers/<dir>, whose binary target
// has the same name, and returns the executable Cargo reports for it,
// wherever the target directory or target triple places it.
func buildRustDriver(dir string) func(t *testing.T, root string) string {
	return func(t *testing.T, root string) string {
		t.Helper()
		cargo := toolOrSkip(t, "cargo")
		cmd := exec.Command(cargo, "build", "--release", "--locked", "--message-format=json-render-diagnostics")
		cmd.Dir = filepath.Join(root, "drivers", dir)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			setupUnavailable(t, "build %s: %v\n%s", dir, err, stderr.String())
		}
		var bin string
		scanner := bufio.NewScanner(&stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
		for scanner.Scan() {
			var msg struct {
				Reason     string  `json:"reason"`
				Executable *string `json:"executable"`
				Target     struct {
					Name string `json:"name"`
				} `json:"target"`
			}
			if json.Unmarshal(scanner.Bytes(), &msg) != nil {
				continue
			}
			if msg.Reason == "compiler-artifact" && msg.Target.Name == dir && msg.Executable != nil {
				bin = *msg.Executable
			}
		}
		if bin == "" {
			t.Fatalf("cargo reported no %s executable", dir)
		}
		return specOf(t, dir, bin)
	}
}

func subjectDrivers() []subjectDriver {
	return []subjectDriver{
		{name: "go-yamlv3", spec: buildGoDriver("go-yamlv3")},
		{name: "yamlprims-go", spec: buildGoDriver("yamlprims-go")},
		{name: "yamlprims-rust", spec: buildRustDriver("yamlprims-rust")},
		{name: "serde-yaml-rust", spec: buildRustDriver("serde-yaml-rust")},
		{name: "python-yaml", spec: func(t *testing.T, root string) string {
			return specOf(t, "python-yaml", toolOrSkip(t, "python3"),
				filepath.Join(root, "drivers", "python-yaml", "driver.py"), "--engine", "builtin-yaml11")
		}},
		{name: "node-yaml", spec: func(t *testing.T, root string) string {
			return specOf(t, "node-yaml", toolOrSkip(t, "node"), filepath.Join(root, "drivers", "node-yaml", "driver.mjs"))
		}},
		{name: "js-host", spec: func(t *testing.T, root string) string {
			return specOf(t, "js-host", jsHostNodeOrSkip(t), filepath.Join(root, "drivers", "js-host", "driver.mjs"),
				"--subject", "baseline-jcs", "--env", "node")
		}},
	}
}

func unsupportedCase(mode string) (model.PackCase, []byte) {
	raw := []byte(mode + "\n")
	sum := sha256.Sum256(raw)
	return model.PackCase{
		CaseID:      "unsupported." + mode,
		Format:      "yaml",
		Axis:        "correctness",
		Profile:     "yaml-core",
		Operation:   "extract_text",
		InputPath:   "inputs/yaml/unsupported.yaml",
		InputSHA256: hex.EncodeToString(sum[:]),
		InputBytes:  int64(len(raw)),
		Expected:    model.CaseExpectation{Outcome: "unsupported"},
	}, raw
}

// checkUnsupported runs one unsupported operation through the same client
// path as docpresser run and validates the resulting observation against the
// observation schema, as the recorder does.
func checkUnsupported(t *testing.T, spec string, input string) error {
	t.Helper()
	client, err := NewClient(spec, "target")
	if err != nil {
		return fmt.Errorf("NewClient: %w", err)
	}
	if err := client.Handshake(context.Background()); err != nil {
		return fmt.Errorf("handshake: %w", err)
	}
	pc, raw := unsupportedCase(input)
	obs, err := client.ExecuteCase(context.Background(), pc, raw)
	if err != nil {
		return fmt.Errorf("ExecuteCase: %w", err)
	}
	if obs.Status != "unsupported" || obs.ErrorCode != "unsupported_operation" {
		return fmt.Errorf("status %q code %q, want unsupported/unsupported_operation", obs.Status, obs.ErrorCode)
	}
	data, err := json.Marshal(obs)
	if err != nil {
		return fmt.Errorf("marshal observation: %w", err)
	}
	reg, regErr := contracts.Registry()
	if regErr != nil {
		t.Fatal(regErr)
	}
	obsC, regErr := reg.Lookup(contracts.ObservationV1)
	if regErr != nil {
		t.Fatal(regErr)
	}
	if err := obsC.Check("observation.schema.json", data); err != nil {
		return fmt.Errorf("observation rejected: %w", err)
	}
	return nil
}

// TestSubjectDriversAnswerUnsupportedOperations sends every in-repository
// subject driver an operation it does not implement. Each must answer
// "unsupported" with an observation the schema accepts; otherwise docpresser
// run rejects the observation and stops.
func TestSubjectDriversAnswerUnsupportedOperations(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range subjectDrivers() {
		t.Run(d.name, func(t *testing.T) {
			spec := d.spec(t, root)
			if err := checkUnsupported(t, spec, "a: 1"); err != nil {
				if strings.HasPrefix(err.Error(), "handshake:") && strings.Contains(err.Error(), "js-yaml") {
					setupUnavailable(t, "%s: %v", d.name, err)
				}
				t.Fatalf("%s: %v", d.name, err)
			}
		})
	}
}

// TestUnsupportedCheckRejectsInvalidPhases shows the check above fails for
// replies that would stop docpresser run, including an upper-case key.
func TestUnsupportedCheckRejectsInvalidPhases(t *testing.T) {
	spec := specOf(t, "faultdriver", buildFaultDriver(t))
	for _, mode := range []string{"unsupported_driver_phase", "unsupported_upper_phase"} {
		t.Run(mode, func(t *testing.T) {
			err := checkUnsupported(t, spec, mode)
			if err == nil || !strings.Contains(err.Error(), "observation rejected") {
				t.Fatalf("checkUnsupported(%s) = %v, want an observation schema rejection", mode, err)
			}
		})
	}
}

// TestJSHostSubjectCannotSelectOOM runs js-host subjects that print the
// phrases containment reads as an out-of-memory kill, or exit 137, through the
// same client and containment path as docpresser run. Each must be recorded as
// a crash, never as oom_killed.
func TestJSHostSubjectCannotSelectOOM(t *testing.T) {
	node := jsHostNodeOrSkip(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	describe := `export function describe() { return { id: "oom-probe", version: "1.0.0" }; }` + "\n"
	bodies := map[string]string{
		"thrown out of memory":          `export function projectJcs() { throw new Error("out of memory"); }`,
		"thrown MemoryError":            `export function projectJcs() { const e = new Error("x"); e.name = "MemoryError"; throw e; }`,
		"stderr Cannot allocate memory": `export function projectJcs() { console.error("Cannot allocate memory"); process.exit(1); }`,
		"unmapped code out of memory":   `export function projectJcs() { return { ok: false, code: "out of memory" }; }`,
		// Base64 of these bytes spells "memoryerror"; the driver must not.
		"thrown base64 speller": `export function projectJcs() { throw new Error("\u0002a&9\u0016\u001eE\u001a+"); }`,
		"exit 137":              `export function projectJcs() { process.exit(137); }`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "entry.mjs"), []byte(describe+body+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			manifest := `{"id":"oom-probe","version":"1.0.0","entry":"entry.mjs","formats":["json"],"operations":["project_jcs"],"codes":{}}`
			if err := os.WriteFile(filepath.Join(dir, "subject.json"), []byte(manifest), 0o600); err != nil {
				t.Fatal(err)
			}
			spec := specOf(t, "js-host", node, filepath.Join(root, "drivers", "js-host", "driver.mjs"),
				"--subject", dir, "--env", "node")
			client, err := NewClient(spec, "target")
			if err != nil {
				t.Fatal(err)
			}
			if err := client.Handshake(context.Background()); err != nil {
				t.Fatalf("handshake: %v", err)
			}
			raw := []byte("[1]")
			sum := sha256.Sum256(raw)
			pc := model.PackCase{
				CaseID:      "oom." + name,
				Format:      "json",
				Axis:        "correctness",
				Operation:   "project_jcs",
				InputPath:   "inputs/json/oom.json",
				InputSHA256: hex.EncodeToString(sum[:]),
				InputBytes:  int64(len(raw)),
			}
			obs, err := client.ExecuteCase(context.Background(), pc, raw)
			if err != nil {
				t.Fatal(err)
			}
			if obs.Status != "crash_signal" {
				t.Fatalf("status %q (exit %d, signal %q), want crash_signal", obs.Status, obs.ExitCode, obs.Signal)
			}
			if obs.ExitCode != 3 {
				t.Fatalf("exit code %d, want the driver's crash exit 3", obs.ExitCode)
			}
		})
	}
}

// TestJSHostClassifierPhrasesMatchContainment keeps the js-host driver's list
// of stderr phrases (the ones its writer must never emit) identical to the
// phrases containment reads as an out-of-memory kill.
func TestJSHostClassifierPhrasesMatchContainment(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	goSource, err := os.ReadFile(filepath.Join(root, "internal", "containment", "containment.go"))
	if err != nil {
		t.Fatal(err)
	}
	var containment []string
	for _, m := range regexp.MustCompile(`strings\.Contains\(stderrStr, "([^"]+)"\)`).FindAllStringSubmatch(string(goSource), -1) {
		containment = append(containment, m[1])
	}
	jsSource, err := os.ReadFile(filepath.Join(root, "drivers", "js-host", "lib", "stderr.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)CLASSIFIER_PHRASES = \[(.*?)\];`).FindStringSubmatch(string(jsSource))
	if block == nil {
		t.Fatal("CLASSIFIER_PHRASES not found in drivers/js-host/lib/stderr.mjs")
	}
	var driver []string
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(block[1], -1) {
		driver = append(driver, m[1])
	}
	sort.Strings(containment)
	sort.Strings(driver)
	if len(containment) == 0 || strings.Join(containment, "\n") != strings.Join(driver, "\n") {
		t.Fatalf("js-host phrases %q, containment phrases %q", driver, containment)
	}
}

// TestJSHostBrowserThroughContainment runs the js-host browser environments
// through the same client and containment path as docpresser run: the
// handshake must succeed and a case must be answered, not classified as a
// timeout, crash or memory kill. It needs the pinned chrome-headless-shell in
// JS_HOST_TEST_BROWSER.
func TestJSHostBrowserThroughContainment(t *testing.T) {
	browser := os.Getenv("JS_HOST_TEST_BROWSER")
	if browser == "" {
		t.Skip("set JS_HOST_TEST_BROWSER to the pinned chrome-headless-shell binary")
	}
	node := jsHostNodeOrSkip(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"browser-strict-csp", "browser-csp-wasm"} {
		t.Run(env, func(t *testing.T) {
			spec := specOf(t, "js-host", node, filepath.Join(root, "drivers", "js-host", "driver.mjs"),
				"--subject", "baseline-jcs", "--env", env, "--browser", browser)
			client, err := NewClient(spec, "target")
			if err != nil {
				t.Fatal(err)
			}
			if err := client.Handshake(context.Background()); err != nil {
				t.Fatalf("handshake: %v", err)
			}
			raw := []byte(`{"b":1,"a":2}`)
			sum := sha256.Sum256(raw)
			pc := model.PackCase{
				CaseID:      "browser." + env,
				Format:      "json",
				Axis:        "correctness",
				Operation:   "project_jcs",
				InputPath:   "inputs/json/browser.json",
				InputSHA256: hex.EncodeToString(sum[:]),
				InputBytes:  int64(len(raw)),
			}
			obs, err := client.ExecuteCase(context.Background(), pc, raw)
			if err != nil {
				t.Fatal(err)
			}
			if obs.Status != "ok" || obs.CanonicalValue != `{"a":2,"b":1}` {
				t.Fatalf("status %q canonical %q (exit %d, signal %q, peak RSS %v)", obs.Status, obs.CanonicalValue, obs.ExitCode, obs.Signal, fmtRSS(obs.PeakRSSBytes))
			}
			t.Logf("peak RSS %s bytes, duration %d ns", fmtRSS(obs.PeakRSSBytes), obs.DurationNs)
		})
	}
}

// TestJSHostWorkerdThroughContainment runs the js-host edge-isolate
// environment through the same client and containment path as docpresser
// run: the handshake must succeed within the coordinator's handshake timeout
// and a case must be answered. It needs the pinned workerd in
// JS_HOST_TEST_WORKERD.
func TestJSHostWorkerdThroughContainment(t *testing.T) {
	workerd := os.Getenv("JS_HOST_TEST_WORKERD")
	if workerd == "" {
		t.Skip("set JS_HOST_TEST_WORKERD to the pinned workerd binary")
	}
	node := jsHostNodeOrSkip(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	spec := specOf(t, "js-host", node, filepath.Join(root, "drivers", "js-host", "driver.mjs"),
		"--subject", "baseline-jcs", "--env", "edge-isolate", "--workerd", workerd)
	client, err := NewClient(spec, "target")
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if err := client.Handshake(context.Background()); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	t.Logf("handshake took %s (coordinator timeout %s)", time.Since(started), handshakeTimeout)
	raw := []byte(`{"b":1,"a":2}`)
	sum := sha256.Sum256(raw)
	pc := model.PackCase{
		CaseID:      "edge.baseline",
		Format:      "json",
		Axis:        "correctness",
		Operation:   "project_jcs",
		InputPath:   "inputs/json/edge.json",
		InputSHA256: hex.EncodeToString(sum[:]),
		InputBytes:  int64(len(raw)),
	}
	obs, err := client.ExecuteCase(context.Background(), pc, raw)
	if err != nil {
		t.Fatal(err)
	}
	if obs.Status != "ok" || obs.CanonicalValue != `{"a":2,"b":1}` {
		t.Fatalf("status %q canonical %q (exit %d, signal %q)", obs.Status, obs.CanonicalValue, obs.ExitCode, obs.Signal)
	}
}

func fmtRSS(v *int64) string {
	if v == nil {
		return "unmeasured"
	}
	return strconv.FormatInt(*v, 10)
}
