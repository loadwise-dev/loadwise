package finish

import (
	"errors"
	iofs "io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/formats"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

// formatsFS is the formats' FileSystem on the real disk.
type formatsFS struct{}

func (formatsFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (formatsFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (formatsFS) Realpath(path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

func (formatsFS) Readlink(path string) (string, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, iofs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return "", false, err
	}
	target, err := os.Readlink(path)
	return target, err == nil, err
}

func (fileSystem formatsFS) ReadSource(path string, maxSize int64) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSize {
		return nil, false, nil
	}
	if real, err := fileSystem.Realpath(path); err != nil || real != path {
		return nil, false, err
	}
	data, err := os.ReadFile(path)
	return data, err == nil, err
}

func renderer(cwd string) text.Renderer {
	return func(format string, entries []text.Entry) string {
		converted := make([]formats.Entry, len(entries))
		for index, entry := range entries {
			converted[index] = formats.Entry(entry)
		}
		output, err := formats.Render(format, converted, formats.Host{FS: formatsFS{}, Cwd: cwd, Windows: !strings.HasPrefix(cwd, "/")})
		if err != nil {
			panic(err)
		}
		return output
	}
}

func resolvedFormat(values *jsv.Object) string {
	if format, ok := values.Get("format").(string); ok {
		return format
	}
	if jsv.Truthy(values.Get("json")) {
		return "json"
	}
	return "text"
}

// sourceRunOf turns a recorded printResult call into a SourceRun with the ported site-fix builders.
func sourceRunOf(env *Env, call recorded, pillar string) SourceRun {
	values, _ := call.Args[1].(*jsv.Object)
	options := selectOptions(env, values)
	if pillar == "" {
		pillar = options.Pillar
		if pillar == "" {
			pillar = "performance"
		}
	}
	project, hasProject := values.Get("project").(string)
	registry := source.BuildersWith(env.SourceBuilderOptions())
	loader := env.Loader()
	fixCommand, _ := values.Get("fixCommand").(string)
	failOn, _ := values.Get("fail-on").(string)
	repository, _ := values.Get("projectDirectory").(string)
	return SourceRun{
		Pillar:            pillar,
		Result:            cloned(call.Args[0]).(*jsv.Object),
		Project:           project,
		HasProject:        hasProject,
		Settings:          options.Settings,
		Skipped:           skippedFor(options, values),
		Ignore:            options.Ignore,
		IncludeContextual: options.IncludeContextual,
		MinImpact:         options.MinImpact,
		FailOn:            failOn,
		AttachFixes: func(findings []*jsv.Object) string {
			return sitefix.AttachSource(findings, loader, registry, sitefix.Options{})
		},
		NeedsJavaScriptFix: PortedExcept(source.AllJavaScriptRules(), func(ruleID string) bool {
			_, ok := registry[ruleID]
			return ok
		}),
		Output: text.SourceOptions{
			Format:              resolvedFormat(values),
			Watch:               jsv.Truthy(values.Get("watch")),
			FixCommand:          fixCommand,
			IncludeContextual:   jsv.Truthy(values.Get("include-contextual")),
			FailOn:              failOn,
			Pillar:              pillar,
			Root:                call.Cwd,
			RepositoryDirectory: repository,
			Render:              renderer(call.Cwd),
		},
	}
}

// printedLines is what a call passed to its print argument, one line each.
func printedLines(call recorded, index int) string {
	var out strings.Builder
	for _, arguments := range call.PrintCalls[index] {
		if len(arguments) > 0 {
			out.WriteString(JSString(arguments[0]))
		}
		out.WriteByte('\n')
	}
	return out.String()
}

// fallbackTally counts the recorded reports the Go finisher sends back to JavaScript, by reason.
type fallbackTally struct {
	mutex   sync.Mutex
	reasons map[string]int
}

func (f *fallbackTally) add(reasons ...string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	for _, reason := range reasons {
		f.reasons[reason]++
	}
}

func (f *fallbackTally) log(t *testing.T, stage string) {
	keys := make([]string, 0, len(f.reasons))
	for key := range f.reasons {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var lines []string
	for _, key := range keys {
		lines = append(lines, key+" "+JSString(float64(f.reasons[key])))
	}
	t.Logf("%s: counts by mode and reason: %s", stage, strings.Join(lines, ", "))
}

func requestFallbacks(call recorded) []string {
	values, _ := call.Args[1].(*jsv.Object)
	baseline, _ := values.Get("baselineOptions").(*jsv.Object)
	format := resolvedFormat(values)
	return RequestFallbacks(Request{
		Baseline:      baseline != nil && jsv.Truthy(baseline.Get("baseline")),
		WriteBaseline: baseline != nil && jsv.Truthy(baseline.Get("writeBaseline")),
		ChangedLines:  jsv.Truthy(values.Get("changedLines")),
		Watch:         jsv.Truthy(values.Get("watch")),
		Format:        format,
		Rendered:      true,
	})
}

func checkSourceOutcome(t *testing.T, call recorded, outcome Outcome, run SourceRun, printIndex int) {
	t.Helper()
	if got, want := outcome.Stdout, printedLines(call, printIndex); got != want {
		t.Errorf("stdout differs\n got: %s\nwant: %s", clip(got), clip(want))
	}
	if want, _ := call.Returned.(float64); float64(outcome.Code) != want {
		t.Errorf("exit code %d, recorded %v", outcome.Code, call.Returned)
	}
	if outcome.Stderr != "" && !strings.Contains(call.Stderr, outcome.Stderr) {
		t.Errorf("stderr %q, recorded %q", outcome.Stderr, call.Stderr)
	}
	sameJSON(t, "result", run.Result, call.After[0])
}

// withRecordedFixes makes run attach, after the ported builders, the fix JavaScript built for each remaining finding,
// so the rest of the finish can be compared for every recorded report.
func withRecordedFixes(run SourceRun, call recorded) SourceRun {
	recordedFixes := map[string]jsv.Value{}
	if after, ok := call.After[0].(*jsv.Object); ok {
		for _, finding := range Findings(after) {
			if fix := finding.Get("fix"); !jsv.IsUndefined(fix) {
				recordedFixes[finding.Str("id")] = fix
			}
		}
	}
	attach := run.AttachFixes
	run.AttachFixes = func(findings []*jsv.Object) string {
		stderr := attach(findings)
		for _, finding := range findings {
			if fix, ok := recordedFixes[finding.Str("id")]; ok && !jsv.Truthy(finding.Get("fix")) {
				finding.Set("fix", jsv.Clone(fix))
			}
		}
		return stderr
	}
	run.NeedsJavaScriptFix = nil
	return run
}

// checkFinish compares the Go finish of every recorded printResult call twice: with the ported builders alone, where
// a report whose findings need an unported builder falls back, and with JavaScript's fixes for the unported rules.
func checkFinish(t *testing.T, stage, pillar string, printIndex int, finish func(*Env, SourceRun) Outcome) {
	tally := &fallbackTally{reasons: map[string]int{}}
	pure, oracle := 0, 0
	eachRecordedCall(t, stage, func(t *testing.T, call recorded) {
		if reasons := requestFallbacks(call); len(reasons) > 0 {
			tally.add(reasons...)
			t.Skip(reasons)
		}
		env := testEnv(call.Cwd)
		run := sourceRunOf(env, call, pillar)
		mode := "default"
		if parts := strings.Split(t.Name(), "/"); len(parts) > 2 && strings.HasSuffix(parts[2], "-all") {
			mode = "all-findings"
		}
		if outcome := finish(env, run); len(outcome.Fallback) > 0 {
			tally.add(prefixed(mode+" fix ", outcome.Fallback)...)
			tally.add(mode + " report falls back")
		} else {
			tally.add(mode + " report in Go")
			tally.add()
			pure++
			checkSourceOutcome(t, call, outcome, run, printIndex)
			return
		}
		run = withRecordedFixes(sourceRunOf(env, call, pillar), call)
		oracle++
		checkSourceOutcome(t, call, finish(env, run), run, printIndex)
	})
	tally.log(t, stage)
	t.Logf("%s: %d reports finished by Go alone, %d with JavaScript's fixes for unported rules", stage, pure, oracle)
}

func TestFinishSourcePillarMatchesRecordings(t *testing.T) {
	checkFinish(t, "performance/cli/cli-output.js#printResult", "", 2, (*Env).FinishSourcePillar)
}

func TestFinishSecurityMatchesRecordings(t *testing.T) {
	checkFinish(t, "shared/reporting/source-report.js#printResult", "security", 3, (*Env).FinishSecurity)
}

func prefixed(prefix string, values []string) []string {
	out := make([]string, len(values))
	for index, value := range values {
		out[index] = prefix + value
	}
	return out
}

// Request is what a recorded `loadwise check` call asked for, as far as these tests' coverage depends on it.
type Request struct {
	// Baseline and WriteBaseline are --baseline and --write-baseline.
	Baseline, WriteBaseline bool
	// ChangedLines is --staged, --uncommitted or --changed-since.
	ChangedLines bool
	// Workspace is --workspace, which limits the maintainability findings to workspace folders.
	Workspace bool
	// Fix is --fix, --only, --fix-selection or --yes: applying fixes is JavaScript's.
	Fix bool
	// Watch is the editor's watch mode.
	Watch bool
	// UnreadVerdicts is a remembered-verdicts store the host could not hand to Env.Remembered.
	UnreadVerdicts bool
	// Format is the resolved output format; Rendered reports whether Env's caller renders it in Go.
	Format   string
	Rendered bool
}

// RequestFallbacks lists why a recorded call is skipped, empty when the Go finisher covers it.
func RequestFallbacks(request Request) []string {
	var reasons []string
	add := func(when bool, reason string) {
		if when {
			reasons = append(reasons, reason)
		}
	}
	add(request.Baseline || request.WriteBaseline, "baseline")
	add(request.ChangedLines, "changed-lines")
	add(request.Workspace, "workspace")
	add(request.Fix, "fix")
	add(request.Watch, "watch")
	add(request.UnreadVerdicts, "remembered-verdicts")
	add(request.Format != "text" && request.Format != "json" && !request.Rendered, "format "+request.Format)
	return reasons
}
