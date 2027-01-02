package checkrun

// A part of a check that fails inside Loadwise leaves the rest of the report: each test fails one part and looks for
// the findings of the others, the name of what was not checked and exit code 2.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

const awaitInLoop = "export async function load(ids: string[]) {\n  for (const id of ids) await fetch('/u/' + id);\n}\n"

// twoPackages is a monorepo of two programs and a component of each, with a swallowed error for reliability.
func twoPackages(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"package.json": `{"name":"root","private":true,"workspaces":["a","b"]}`,
	}
	for _, name := range []string{"a", "b"} {
		files[name+"/package.json"] = `{"name":"` + name + `","version":"1.0.0"}`
		files[name+"/tsconfig.json"] = `{"compilerOptions":{"strict":true},"include":["src"]}`
		files[name+"/src/load.ts"] = awaitInLoop
		files[name+"/src/"+strings.ToUpper(name)+".vue"] = "<template><img src=\"a.png\"></template>\n"
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func containedRun(t *testing.T, root string, environment map[string]string, options Options, args ...string) *Result {
	t.Helper()
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	getenv := modeEnvironment(t.TempDir())
	options.Cwd, options.Argv, options.PackageRoot = root, append([]string{"check"}, args...), packageRoot
	options.Getenv = func(name string) string {
		if value, given := environment[name]; given {
			return value
		}
		return getenv(name)
	}
	result, err := Run(options)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func wants(t *testing.T, result *Result, stdout, stderr []string) {
	t.Helper()
	if result.Code != invalidInputCode {
		t.Errorf("exit code %d, want 2", result.Code)
	}
	for _, text := range stdout {
		if !strings.Contains(result.Stdout, text) {
			t.Errorf("stdout lacks %q:\n%s", text, result.Stdout)
		}
	}
	for _, text := range stderr {
		if !strings.Contains(result.Stderr, text) {
			t.Errorf("stderr lacks %q:\n%s", text, result.Stderr)
		}
	}
}

// failOneProgram turns the outcome of the first program of each request into an error.
func failOneProgram(request *protocol.Request, replies []*protocol.Reply) []*protocol.Reply {
	for index, reply := range replies {
		if reply.Kind == "outcome" && reply.Outcome != nil && reply.Outcome.Index == request.Jobs[0].Index {
			failed := reply.Outcome.Index
			replies[index] = &protocol.Reply{Kind: "error", Index: &failed, Message: "injected program failure"}
		}
	}
	return replies
}

func TestFailedAnalyzerFileCounts(t *testing.T) {
	root := writeProject(t, map[string]string{
		"tsconfig.json":        `{"include":["src"]}`,
		"loadwise.config.json": `{"ignore":["generated/**"]}`,
		"src/index.ts":         countSource,
	})
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	failAnalyzers := func(request *protocol.Request, replies []*protocol.Reply) []*protocol.Reply {
		for _, reply := range replies {
			outcome := reply.Outcome
			if outcome == nil || len(outcome.Scanned) == 0 {
				continue
			}
			outcome.AnalyzerSkips = map[string][]protocol.SkippedFile{}
			for _, pillar := range request.Pillars {
				skip := protocol.SkippedFile{File: outcome.Scanned[0], Reason: pillar + " failed"}
				if request.SeparatesAnalyzerSkips {
					outcome.AnalyzerSkips[pillar] = []protocol.SkippedFile{skip}
				} else {
					outcome.SkippedFiles = append(outcome.SkippedFiles, skip)
				}
			}
		}
		return replies
	}
	for _, args := range [][]string{{"perf"}, {"perf", "--json"}, {"rel", "--json"}, {"check", "--json", "--only", "perf,rel"}} {
		options := Options{Argv: args, Cwd: root, PackageRoot: packageRoot, Getenv: modeEnvironment(t.TempDir()), answers: failAnalyzers}
		run := RunStandalone
		if args[0] == "check" {
			run = Run
		}
		result, err := run(options)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(result.Stderr, "every source file matches") {
			t.Errorf("%v: blamed ignore settings for analyzer failures: %s", args, result.Stderr)
		}
		if !slices.Contains(args, "--json") {
			wants(t, result, []string{"0 file(s) checked"}, nil)
			continue
		}
		wants(t, result, []string{"performance failed"}, nil)
		if args[0] != "perf" && !strings.Contains(result.Stdout, "reliability failed") {
			t.Errorf("%v: missing reliability skip: %s", args, result.Stdout)
		}
		expected := 1
		if args[0] == "check" {
			expected = 2
		}
		if strings.Count(result.Stdout, `"scannedFiles": 0`) != expected {
			t.Errorf("%v: expected %d reports with zero files checked: %s", args, expected, result.Stdout)
		}
	}
}

func TestAFailedProgramLeavesTheOthersReported(t *testing.T) {
	root := twoPackages(t)
	result := containedRun(t, root, nil, Options{answers: failOneProgram}, "--json", "--all-findings", "--only", "perf,rel")
	wants(t, result, []string{`"skippedFiles"`, "injected program failure", "http-in-loop"}, []string{debugNote, unexpectedErrorNote})
	if result.Launcher.CrashReport {
		t.Error("a run that did not opt in asks for a crash report")
	}

	reporting := containedRun(t, root, map[string]string{"LOADWISE_CRASH_REPORTS": "1"}, Options{answers: failOneProgram}, "--only", "perf")
	if !reporting.Launcher.CrashReport || strings.Contains(reporting.Stderr, unexpectedErrorNote) {
		t.Errorf("an opted-in run: %+v %s", reporting.Launcher, reporting.Stderr)
	}
}

// Options that exclude each other are the project's mistake, so nothing says that Loadwise failed.
func TestAnInvalidCompilerOptionIsNoFaultOfLoadwise(t *testing.T) {
	root := twoPackages(t)
	config := `{"compilerOptions":{"module":"ESNext","moduleResolution":"NodeNext"},"include":["src"]}`
	if err := os.WriteFile(filepath.Join(root, "a", "tsconfig.json"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	reporting := map[string]string{"LOADWISE_CRASH_REPORTS": "1"}
	result := containedRun(t, root, reporting, Options{}, "--json", "--all-findings", "--only", "perf")
	wants(t, result, []string{"a/tsconfig.json", "Invalid compiler configuration", "http-in-loop"}, []string{"Note: Invalid compiler configuration"})
	if output := result.Stdout + result.Stderr; strings.Contains(output, "Internal error") || strings.Contains(output, debugNote) {
		t.Errorf("a config mistake is reported as a fault:\n%s", output)
	}
	if result.Launcher.CrashReport {
		t.Error("a config mistake asks for a crash report")
	}
}

func TestModuleKindsTypeScript7RemovedAreScanned(t *testing.T) {
	configs := map[string]string{
		"amd":              `{"compilerOptions":{"module":"amd"},"include":["src"]}`,
		"amd, one file":    `{"compilerOptions":{"module":"amd","moduleResolution":"node10","outFile":"out.js"},"include":["src"]}`,
		"umd":              `{"compilerOptions":{"module":"umd","moduleResolution":"node10"},"include":["src"]}`,
		"system":           `{"compilerOptions":{"module":"system"},"include":["src"]}`,
		"system, classic":  `{"compilerOptions":{"module":"system","moduleResolution":"classic"},"include":["src"]}`,
		"commonjs, node10": `{"compilerOptions":{"module":"commonjs","moduleResolution":"node10"},"include":["src"]}`,
	}
	for name, config := range configs {
		t.Run(name, func(t *testing.T) {
			root := twoPackages(t)
			if err := os.WriteFile(filepath.Join(root, "a", "tsconfig.json"), []byte(config), 0o644); err != nil {
				t.Fatal(err)
			}
			result := containedRun(t, root, nil, Options{}, "--json", "--all-findings", "--only", "perf")
			if result.Code == invalidInputCode || !strings.Contains(result.Stdout, "a/src/load.ts") {
				t.Errorf("the project was not scanned, exit code %d:\n%s%s", result.Code, result.Stdout, result.Stderr)
			}
		})
	}
}

func TestABundlerResolutionTheProjectChoseIsStillChecked(t *testing.T) {
	root := twoPackages(t)
	config := `{"compilerOptions":{"module":"amd","moduleResolution":"bundler"},"include":["src"]}`
	if err := os.WriteFile(filepath.Join(root, "a", "tsconfig.json"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	result := containedRun(t, root, nil, Options{}, "--json", "--all-findings", "--only", "perf")
	wants(t, result, []string{"a/tsconfig.json", "Invalid compiler configuration", "'bundler'"}, nil)
}

func TestAFailedScanWritesNoBaseline(t *testing.T) {
	root := twoPackages(t)
	result := containedRun(t, root, nil, Options{answers: failOneProgram}, "--write-baseline", "--only", "perf")
	wants(t, result, nil, []string{"Cannot write the performance baseline"})
	if _, err := os.Stat(filepath.Join(root, "loadwise-baseline.json")); !os.IsNotExist(err) {
		t.Errorf("a baseline was written: %v", err)
	}
}

func TestAFailedMarkupFileIsSkippedAlone(t *testing.T) {
	root := twoPackages(t)
	failComponent := func(request *protocol.Request, replies []*protocol.Reply) []*protocol.Reply {
		if len(request.Scans) != 1 || request.Scans[0].Kind != "markup" {
			return replies
		}
		var payload struct{ Files []string }
		if err := json.Unmarshal(request.Scans[0].Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(payload.Files, func(file string) bool { return strings.HasSuffix(file, "A.vue") }) {
			return []*protocol.Reply{{Kind: "error", Scan: "markup", Message: "injected markup failure"}}
		}
		return replies
	}
	result := containedRun(t, root, nil, Options{answers: failComponent}, "--json", "--all-findings", "--only", "a11y")
	wants(t, result, []string{"a/src/A.vue", "injected markup failure", "b/src/B.vue", "a11y-img-missing-alt"}, []string{debugNote})
}

func TestAFailedStandaloneFileIsSkippedAlone(t *testing.T) {
	root := twoPackages(t)
	// Loose TypeScript now gets a full program. Tool configs remain eligible
	// for the standalone reliability pass.
	loose := filepath.Join(root, "a", "scripts", "build.config.js")
	if err := os.MkdirAll(filepath.Dir(loose), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(loose, []byte("export default {};\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	failed := false
	failFile := func(_ *protocol.Request, replies []*protocol.Reply) []*protocol.Reply {
		for _, reply := range replies {
			if reply.Kind == "standalone" && len(reply.Standalone) > 0 {
				reply.Standalone[0].Error, failed = "injected standalone failure", true
			}
		}
		return replies
	}
	result := containedRun(t, root, nil, Options{answers: failFile}, "--json", "--all-findings", "--only", "rel,perf")
	if !failed {
		t.Fatal("the check swept no file")
	}
	wants(t, result, []string{"a/scripts/build.config.js", "injected standalone failure", "http-in-loop"}, []string{debugNote})
}

func TestSharedFailureRethrowKeepsOnlyTheHintInReview(t *testing.T) {
	const message = "Cannot read file 'x'."
	const labelled = "The accessibility checker failed: " + message + "\n"
	review := labelled
	if got := sharedFailureRethrow(message, &review); got != failureLines(message) || review != labelled+unexpectedErrorNote+"\n" {
		t.Fatalf("CLI rethrow = %q, review = %q", got, review)
	}
	if got := sharedFailureRethrow(message, nil); got != failureLines(message) {
		t.Fatalf("CLI rethrow without review = %q", got)
	}
	review = ""
	if got := sharedFailureRethrow("Project config does not exist: x", &review); got != "" || review != "" {
		t.Fatalf("expected failure added a rethrow %q or review hint %q", got, review)
	}
}

func TestSharedReviewNotesKeepFailureWithItsChecker(t *testing.T) {
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	root := twoPackages(t)
	t.Chdir(root)
	const failure = "injected accessibility failure"
	scan, err := scanCheck(Options{
		Cwd: root, PackageRoot: packageRoot, Getenv: modeEnvironment(t.TempDir()),
		Argv: []string{"check", "--review", "--only", "perf,a11y"},
		finishing: func(checker string) {
			if checker == "a11y" {
				panic(failure)
			}
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	notes := reviewNotes(checkers(scan.context.Plan.Check.Selected), scan.runs)
	if len(notes) != 2 || notes[1].pillar != "accessibility" || strings.Contains(notes[0].stderr, failure) ||
		!strings.Contains(notes[1].stderr, failure) || !strings.Contains(notes[1].stderr, debugNote) {
		t.Fatalf("review notes = %+v", notes)
	}
	if strings.Count(scan.runs[0].Stderr, failure) != 1 || scan.runs[1].Stderr != "" {
		t.Fatalf("CLI notes changed: %q, %q", scan.runs[0].Stderr, scan.runs[1].Stderr)
	}
}

func TestAFailedCheckerLeavesTheOthersReported(t *testing.T) {
	root := twoPackages(t)
	panicPerformance := func(checker string) {
		if checker == "perf" {
			panic("injected finishing failure")
		}
	}
	result := containedRun(t, root, nil, Options{finishing: panicPerformance}, "--all-findings", "--only", "perf,rel,a11y")
	wants(t, result, []string{"a11y-img-missing-alt"}, []string{"The performance checker failed: injected finishing failure", debugNote})

	failMaint := func(request *protocol.Request, replies []*protocol.Reply) []*protocol.Reply {
		if len(request.Scans) == 1 && request.Scans[0].Kind == "maint" {
			return []*protocol.Reply{{Kind: "error", Scan: "maint", Message: "injected maint failure"}}
		}
		return replies
	}
	result = containedRun(t, root, nil, Options{answers: failMaint}, "--all-findings", "--only", "perf,maint")
	wants(t, result, []string{"http-in-loop"}, []string{"The maintainability checker failed", "injected maint failure", debugNote})
}

// The maint engine lists a file it failed on as skipped and sends the details beside it.
func TestAFailedMaintFileIsSkippedAlone(t *testing.T) {
	failFile := func(request *protocol.Request, replies []*protocol.Reply) []*protocol.Reply {
		if len(request.Scans) != 1 || request.Scans[0].Kind != "maint" {
			return replies
		}
		answer := replies[slices.IndexFunc(replies, func(reply *protocol.Reply) bool { return reply.Scan == "maint" })]
		var result map[string]any
		if err := json.Unmarshal(answer.Result, &result); err != nil {
			t.Fatal(err)
		}
		result["skippedFiles"] = []map[string]string{{"file": "a/src/broken.ts", "reason": "Internal error: injected maint failure"}}
		result["defects"] = []string{"a/src/broken.ts: injected maint failure\nstack"}
		changed, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		answer.Result = changed
		return replies
	}
	root := twoPackages(t)
	result := containedRun(t, root, nil, Options{answers: failFile}, "--json", "--all-findings", "--only", "maint")
	wants(t, result, []string{"a/src/broken.ts", "injected maint failure"}, []string{debugNote, unexpectedErrorNote})
	if strings.Contains(result.Stdout, `"defects"`) {
		t.Errorf("the details reached the report:\n%s", result.Stdout)
	}

	containedRun(t, root, nil, Options{answers: failFile}, "--write-baseline", "--only", "maint")
	if written, err := filepath.Glob(filepath.Join(root, "*baseline*")); err != nil || len(written) > 0 {
		t.Errorf("a baseline was written: %v %v", written, err)
	}
}
