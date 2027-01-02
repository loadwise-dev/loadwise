package text

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

const (
	sourceOutputStage   = "performance/cli/cli-output.js#printSourceOutput"
	securityResultStage = "shared/reporting/source-report.js#printResult"
	securityReportStage = "shared/reporting/source-report.js#printSourceReport"
	maintScanStage      = "maintainability/cli.js#printScanReport"
	maintTextStage      = "maintainability/cli.js#printTextReport"
	checkTextStage      = "shared/check.js#printCheckTextReport"
	checkStructuredName = "shared/check.js#printStructuredReport"
)

// tally counts passing and failing calls per stage and run.
type tally struct {
	pass, fail map[string]int
	failures   []string
}

func newTally() *tally { return &tally{pass: map[string]int{}, fail: map[string]int{}} }

func (t *tally) record(key string, got, want string, label string) {
	if got == want {
		t.pass[key]++
		return
	}
	t.fail[key]++
	if len(t.failures) < 12 {
		t.failures = append(t.failures, label+"\n"+firstDifference(got, want))
	}
}

func firstDifference(got, want string) string {
	gotLines, wantLines := strings.Split(got, "\n"), strings.Split(want, "\n")
	for index := 0; index < max(len(gotLines), len(wantLines)); index++ {
		var gotLine, wantLine string
		if index < len(gotLines) {
			gotLine = gotLines[index]
		}
		if index < len(wantLines) {
			wantLine = wantLines[index]
		}
		if gotLine != wantLine || index >= len(gotLines) || index >= len(wantLines) {
			return fmt.Sprintf("  line %d\n  got:  %q\n  want: %q", index+1, gotLine, wantLine)
		}
	}
	return "  (equal lines, different bytes)"
}

func goldenRoots(t *testing.T) []string {
	var roots []string
	if root := golden.Root(); root != "" {
		roots = append(roots, root)
		if v2 := root + "-v2"; isDirectory(v2) {
			roots = append(roots, v2)
		}
	}
	if len(roots) == 0 {
		t.Skip(golden.RootVariable + " is not set")
	}
	return roots
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func TestGoldenOutputs(t *testing.T) {
	results := newTally()
	for _, root := range goldenRoots(t) {
		names, err := golden.Runs(root)
		if err != nil {
			t.Fatal(err)
		}
		set := filepath.Base(root)
		for _, name := range names {
			run, err := golden.LoadRun(filepath.Join(root, filepath.FromSlash(name)))
			if err != nil {
				t.Fatalf("%s/%s: %v", set, name, err)
			}
			checkRun(t, results, set+" "+name, run)
		}
	}
	keys := make([]string, 0, len(results.pass)+len(results.fail))
	seen := map[string]bool{}
	for _, counts := range []map[string]int{results.pass, results.fail} {
		for key := range counts {
			if !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
	}
	sort.Strings(keys)
	var report strings.Builder
	totalPass, totalFail := 0, 0
	for _, key := range keys {
		fmt.Fprintf(&report, "%-70s pass %4d fail %d\n", key, results.pass[key], results.fail[key])
		totalPass += results.pass[key]
		totalFail += results.fail[key]
	}
	t.Logf("byte-identity by stage and run:\n%sTOTAL pass %d fail %d", report.String(), totalPass, totalFail)
	if out := os.Getenv("LOADWISE_TEXT_REPORT"); out != "" {
		_ = os.WriteFile(out, []byte(report.String()+fmt.Sprintf("TOTAL pass %d fail %d\n", totalPass, totalFail)), 0o644)
	}
	for _, failure := range results.failures {
		t.Error(failure)
	}
	if totalPass == 0 {
		t.Fatal("no recorded calls were compared")
	}
}

func checkRun(t *testing.T, results *tally, label string, run *golden.Run) {
	signals := map[string]Signals{}
	defer func() { checkSignals(results, label, run, signals) }()
	for _, process := range run.Processes {
		bySeq := map[int]*golden.Call{}
		for _, call := range process.Calls {
			bySeq[call.Seq] = call
		}
		for _, call := range process.Calls {
			key := strings.TrimSuffix(call.Name[strings.LastIndex(call.Name, "/")+1:], ".js") + " " + label
			switch call.Name {
			case sourceOutputStage:
				options := sourceOptions(call.Args[1], call.Args[2], call.Cwd)
				got, signal := SourcePillarOutput(cloneObject(call.Args[0]), options)
				results.record(key, got, printed(call, 3), key+" seq "+fmt.Sprint(call.Seq))
				signals[options.Pillar] = signal
			case securityResultStage:
				// The JSON branch prints before the stage returns; earlier recordings lack printSourceReport, so
				// the result after the call stands in for its argument.
				if hasChild(process, call.Seq, securityReportStage) {
					continue
				}
				options := sourceOptions(call.Args[1], jsv.Undefined, call.Cwd)
				got, signal := SecurityOutput(cloneObject(call.After[0]), options)
				results.record(key, got, printed(call, 3), key+" seq "+fmt.Sprint(call.Seq))
				signals["security"] = signal
			case securityReportStage:
				parent := bySeq[call.Parent]
				if parent == nil {
					continue
				}
				options := sourceOptions(call.Args[1], call.Args[2], call.Cwd)
				extra := objectOf(call.Args[3])
				options.Format = jsString(extra.Get("format"))
				if incomplete, ok := extra.Get("incomplete").(string); ok {
					options.Incomplete = incomplete
				}
				got, signal := SecurityOutput(cloneObject(call.Args[0]), options)
				results.record(key, got, printed(parent, 3), key+" seq "+fmt.Sprint(call.Seq))
				signals["security"] = signal
			case maintScanStage, maintTextStage:
				options := maintOptions(call.Args[1], call.Cwd)
				if call.Name == maintTextStage {
					options.Format = "text"
				}
				got, signal := MaintOutput(cloneObject(call.Args[0]), options)
				results.record(key, got, call.Stdout, key+" seq "+fmt.Sprint(call.Seq))
				if call.Name == maintScanStage {
					signals["maintainability"] = signal
				}
			case checkTextStage:
				options, runs, exitCode := checkInputs(call)
				got, gotErr := CheckText(options, runs, exitCode)
				results.record(key, got, call.Stdout, key+" seq "+fmt.Sprint(call.Seq))
				results.record(key+" (stderr)", gotErr, call.Stderr, key+" stderr")
				if strings.HasPrefix(run.Stdout, "Scope: ") {
					results.record("full run stdout "+label, ScanScope(options, "")+got, run.Stdout, "full run "+label)
				}
			case checkStructuredName:
				options := objectOf(call.Args[0])
				if options.Get("format") != "json" {
					continue
				}
				results.record(key, CheckJSON(objectOf(call.Args[2]), CombinedInput{}), call.Stdout, key+" seq "+fmt.Sprint(call.Seq))
				input := combinedInputFromRecording(call)
				rebuilt := CheckJSON(CombinedReport(input), input)
				results.record("CombinedReport "+label, rebuilt, call.Stdout, "CombinedReport "+label)
			}
		}
	}
}

// checkSignals compares the signals of each text report with the finding count and automatic-fix flag the parent
// check received from that checker. The source checkers share one child process, whose single automatic-fix signal
// the parent credits to the first of them (pillars.ts), so their flags are compared combined.
func checkSignals(results *tally, label string, run *golden.Run, signals map[string]Signals) {
	sharedFixes := false
	for jsonKey, signal := range signals {
		if jsonKey != "maintainability" {
			sharedFixes = sharedFixes || signal.HasAutomaticFixes
		}
	}
	for _, call := range run.Calls(checkTextStage) {
		options := objectOf(call.Args[0])
		runs := arrayOf(call.Args[1])
		firstShared := true
		for index, item := range arrayOf(options.Get("selected")) {
			jsonKey := jsString(objectOf(item).Get("jsonKey"))
			signal, ok := signals[jsonKey]
			child := objectOf(runs[index])
			if !ok || child == nil || !signal.Text {
				continue
			}
			automatic := signal.HasAutomaticFixes
			if jsonKey != "maintainability" {
				automatic = firstShared && sharedFixes
				firstShared = false
			}
			count, _ := child.Int("findingCount")
			want := fmt.Sprintf("count %d automatic %v", count, truthy(child, "hasAutomaticFixes"))
			got := fmt.Sprintf("count %d automatic %v", signal.FindingCount, automatic)
			results.record("signals "+label, got, want, "signals "+jsonKey+" "+label)
		}
	}
}

// combinedInputFromRecording rebuilds CombinedReport's input from a recorded printStructuredReport call: the parsed
// reports are recorded, and each checker's run is inferred from its recorded coverage.
func combinedInputFromRecording(call *golden.Call) CombinedInput {
	options := objectOf(call.Args[0])
	coverage := objectOf(call.Args[4])
	parsed := arrayOf(call.Args[3])
	input := CombinedInput{Format: jsString(options.Get("format")), Unreadable: map[int]bool{}}
	if unused, ok := objectOf(call.Args[2]).Array("unusedDismissals"); ok {
		input.UnusedDismissals = unused
	}
	for index, item := range arrayOf(options.Get("selected")) {
		checker := objectOf(item)
		input.Selected = append(input.Selected, Checker{
			Name: jsString(checker.Get("name")), Title: jsString(checker.Get("title")), JSONKey: jsString(checker.Get("jsonKey")),
		})
		var report *jsv.Object
		if index < len(parsed) {
			report = objectOf(parsed[index])
		}
		input.Parsed = append(input.Parsed, report)
		status := objectOf(field(coverage, input.Selected[index].JSONKey))
		run := &ChildRun{}
		switch {
		case status == nil:
		case status.Get("status") == "not-applicable":
			run.NotApplicable = jsString(status.Get("reason"))
		case status.Get("reason") == noSourceConfigReason:
			run = nil
		default:
			code, _ := status.Int("exitCode")
			run.Code = code
		}
		input.Runs = append(input.Runs, run)
	}
	return input
}

func hasChild(process *golden.Process, seq int, name string) bool {
	for _, call := range process.Calls {
		if call.Parent == seq && call.Name == name {
			return true
		}
	}
	return false
}

// printed is what a stage wrote: its stdout, or the lines it passed to its print argument.
func printed(call *golden.Call, index int) string {
	var out strings.Builder
	for _, arguments := range call.PrintCalls[index] {
		if len(arguments) > 0 {
			out.WriteString(jsString(arguments[0]))
		}
		out.WriteByte('\n')
	}
	if out.Len() == 0 {
		return call.Stdout
	}
	return out.String()
}

func cloneObject(value jsv.Value) *jsv.Object {
	return objectOf(jsv.Clone(value))
}

func resolveFormat(values *jsv.Object) string {
	if format, ok := values.Get("format").(string); ok {
		return format
	}
	if truthy(values, "json") {
		return "json"
	}
	return "text"
}

func sourceOptions(valuesArgument, baselineArgument jsv.Value, cwd string) SourceOptions {
	values := objectOf(valuesArgument)
	pillar, ok := values.Get("sourcePillar").(string)
	if !ok {
		pillar = "performance"
	}
	fixCommand, _ := values.Get("fixCommand").(string)
	failOn, _ := values.Get("fail-on").(string)
	repository, _ := values.Get("projectDirectory").(string)
	return SourceOptions{
		Format:              resolveFormat(values),
		Watch:               truthy(values, "watch"),
		FixCommand:          fixCommand,
		IncludeContextual:   truthy(values, "include-contextual"),
		FailOn:              failOn,
		ChangedLines:        truthy(values, "changedLines"),
		Baseline:            BaselineFromObject(baselineArgument),
		Pillar:              pillar,
		Root:                cwd,
		RepositoryDirectory: repository,
	}
}

func optionalString(object *jsv.Object, key string) *string {
	if text, ok := field(object, key).(string); ok {
		return &text
	}
	return nil
}

func stringList(value jsv.Value) []string {
	items, _ := value.([]any)
	texts := make([]string, 0, len(items))
	for _, item := range items {
		texts = append(texts, jsString(item))
	}
	return texts
}

func maintOptions(argument jsv.Value, cwd string) MaintOptions {
	options := objectOf(argument)
	values := objectOf(options.Get("values"))
	directory, _ := options.Get("directory").(string)
	boundaries, _ := field(objectOf(options.Get("policy")), "boundaries").([]any)
	engine, _ := values.Get("engine").(string)
	return MaintOptions{
		Format:    jsString(options.Get("format")),
		Root:      jsString(options.Get("root")),
		Cwd:       cwd,
		Directory: directory,
		Values: MaintValues{
			Config:            optionalString(values, "config"),
			LoadwiseConfig:    optionalString(values, "loadwise-config"),
			Workspace:         stringList(values.Get("workspace")),
			Ignore:            stringList(values.Get("ignore")),
			Engine:            engine,
			Staged:            truthy(values, "staged"),
			ChangedSince:      optionalString(values, "changed-since"),
			IncludeContextual: truthy(values, "include-contextual"),
		},
		Baseline:            BaselineFromObject(options.Get("baseline")),
		PolicyHasBoundaries: len(boundaries) > 0,
		ChangedLines:        jsv.Truthy(options.Get("changes")),
		Windows:             isWindowsPath(cwd),
	}
}

func isWindowsPath(path string) bool { return len(path) >= 2 && path[1] == ':' }

// checkInputs turns a recorded printCheckTextReport call into its Go inputs. The project facts JavaScript computes by
// walking the project are not recorded: the project config is read from disk, and whether the projects are
// read-only or fully covered is read back from the recorded output, which states it.
func checkInputs(call *golden.Call) (CheckOptions, []*ChildRun, int) {
	options := objectOf(call.Args[0])
	values := objectOf(options.Get("values"))
	baseline := objectOf(options.Get("baselineOptions"))
	directory := jsString(options.Get("directory"))
	windows := isWindowsPath(call.Cwd)
	var selected []Checker
	for _, item := range arrayOf(options.Get("selected")) {
		checker := objectOf(item)
		selected = append(selected, Checker{
			Name: jsString(checker.Get("name")), Title: jsString(checker.Get("title")), JSONKey: jsString(checker.Get("jsonKey")),
		})
	}
	var runs []*ChildRun
	for _, item := range arrayOf(call.Args[1]) {
		object := objectOf(item)
		if object == nil {
			runs = append(runs, nil)
			continue
		}
		code, _ := object.Int("code")
		child := &ChildRun{
			Code:              code,
			Stdout:            jsString(object.Get("stdout")),
			Stderr:            jsString(object.Get("stderr")),
			HasAutomaticFixes: truthy(object, "hasAutomaticFixes"),
		}
		if notApplicable, ok := object.Get("notApplicable").(string); ok {
			child.NotApplicable = notApplicable
		}
		if count, ok := object.Int("findingCount"); ok {
			child.FindingCount = &count
		}
		runs = append(runs, child)
	}
	exitCode, _ := jsv.Value(call.Args[2]).(float64)
	projectPath := pathFlavor(windows).RelativePosix(call.Cwd, call.Cwd, directory)
	if projectPath == "" {
		projectPath = "."
	}
	hasConfig := false
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		if info, err := os.Stat(filepath.Join(directory, name)); err == nil && !info.IsDir() {
			hasConfig = true
		}
	}
	return CheckOptions{
		ProjectPath: projectPath,
		Selected:    selected,
		Values: CheckValues{
			Staged:            truthy(values, "staged"),
			Uncommitted:       truthy(values, "uncommitted"),
			ChangedSince:      optionalString(values, "changed-since"),
			Workspace:         stringList(values.Get("workspace")),
			Config:            optionalString(values, "config"),
			Online:            truthy(values, "online"),
			IncludeContextual: truthy(values, "include-contextual"),
			MinImpact:         optionalString(values, "min-impact"),
			Ignore:            stringList(values.Get("ignore")),
			Only:              optionalString(values, "only"),
			Skip:              optionalString(values, "skip"),
		},
		BaselineRead:         truthy(baseline, "baseline"),
		BaselineWrite:        truthy(baseline, "writeBaseline"),
		Windows:              windows,
		UsesReadOnlyProjects: strings.Contains(call.Stdout, inferredProjectFixGuidance),
		CompleteFixCoverage:  strings.Contains(call.Stdout, "\nPreview automatic fixes:\n"),
		HasProjectConfig:     hasConfig,
	}, runs, int(exitCode)
}

func arrayOf(value jsv.Value) []any {
	items, _ := value.([]any)
	return items
}
