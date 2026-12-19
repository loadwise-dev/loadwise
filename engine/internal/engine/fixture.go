package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"runtime/debug"
	"sort"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/bundled"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/parser"
	"github.com/microsoft/typescript-go/internal/tsoptions"
	"github.com/microsoft/typescript-go/internal/tspath"
	"github.com/microsoft/typescript-go/internal/vfs/vfstest"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// The fixture command replays the JavaScript engine's recorded rule tests ("goldens") through the Go engine. It reads
// one JSON line per golden, {"path": ..., "golden": {...}}, and answers one line per golden:
// {"path", "status": "ok"|"unsupported"|"error", "reason"?, "findings": [...]}. The findings are the Go engine's, in
// the order and with the keys the scan would report them; comparing them with the golden is the driver's job
// (scripts/go-engine/fixtures.mjs).
//
// What a golden's entry names decides how it is replayed:
//   - analyzeFile: the analyzer of the golden's checker runs on the target file of an in-memory program.
//   - scanWithFixes, verifyFix.scanProject and analyzeSources: the same for every target of every program the scan
//     planned, with the findings of all programs sorted like the scan's compareFindings.
//   - a file entry of the reliability analyzer (checkSwallowedErrors): only that entry runs, on a program or, for
//     hasChecker false, on a bare parsed file, as the test called the TypeScript function directly.
//   - a node entry (checkRedisCall): only that entry runs, on every node of the target its hook accepts, and the
//     findings are the raw reports (fixture_direct.go).
//
// Everything else is reported as unsupported with the reason.

// fixtureStandaloneRoot is where a golden without a project root keeps its files.
const fixtureStandaloneRoot = "/lw-standalone"

// unsupportedFixture is what replay returns for a golden the runner cannot reproduce yet.
type unsupportedFixture struct{ reason string }

func (u unsupportedFixture) Error() string { return u.reason }

func unsupported(format string, arguments ...any) error {
	return unsupportedFixture{reason: fmt.Sprintf(format, arguments...)}
}

type fixtureLine struct {
	Path   string        `json:"path"`
	Golden fixtureGolden `json:"golden"`
}

type fixtureProgramPlan struct {
	Compiler  map[string]json.RawMessage `json:"compiler"`
	RootNames []string                   `json:"rootNames"`
	Targets   []string                   `json:"targets"`
	Analyzers []string                   `json:"analyzers"`
}

type fixtureConfig struct {
	Comments bool                 `json:"comments"`
	Programs []fixtureProgramPlan `json:"programs"`
}

type fixtureGolden struct {
	Checker      string                       `json:"checker"`
	Entry        string                       `json:"entry"`
	Compiler     map[string]json.RawMessage   `json:"compiler"`
	Policy       map[string]json.RawMessage   `json:"policy"`
	Config       fixtureConfig                `json:"config"`
	Root         string                       `json:"root"`
	RootNames    []string                     `json:"rootNames"`
	Target       string                       `json:"target"`
	ReportedAs   string                       `json:"reportedAs"`
	Files        map[string]string            `json:"files"`
	VirtualFiles map[string]json.RawMessage   `json:"virtualFiles"`
	ScriptKind   *int                         `json:"scriptKind"`
	Expected     []map[string]json.RawMessage `json:"expected"`
}

type fixtureReply struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// Note says in what the replay of a passing or failing golden differs from the recorded test.
	Note     string            `json:"note,omitempty"`
	Findings []json.RawMessage `json:"findings"`
}

var fixturePillars = map[string]string{"perf": "performance", "rel": "reliability", "sec": "security", "a11y": "accessibility"}

// RunFixtures answers the fixture command: one reply line per golden line, until the input ends.
func RunFixtures(input io.Reader, output io.Writer) error {
	if err := rule.Verify(); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(input, 1<<20)
	writer := bufio.NewWriter(output)
	for {
		line, readError := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			encoded, err := json.Marshal(replayFixtureLine(line))
			if err != nil {
				return err
			}
			writer.Write(encoded)
			writer.WriteByte('\n')
			if err := writer.Flush(); err != nil {
				return err
			}
		}
		if readError == io.EOF {
			return nil
		}
		if readError != nil {
			return readError
		}
	}
}

func replayFixtureLine(line []byte) (reply *fixtureReply) {
	reply = &fixtureReply{Findings: []json.RawMessage{}}
	defer func() {
		if failure := recover(); failure != nil {
			reply.Status = "error"
			reply.Reason = fmt.Sprintf("the Go engine panicked: %v\n%s", failure, debug.Stack())
			reply.Findings = []json.RawMessage{}
		}
	}()
	var parsed fixtureLine
	if err := json.Unmarshal(line, &parsed); err != nil {
		reply.Status = "error"
		reply.Reason = "the fixture line is not valid: " + err.Error()
		return reply
	}
	reply.Path = parsed.Path
	findings, err := replayGolden(&parsed.Golden)
	var notSupported unsupportedFixture
	switch {
	case errors.As(err, &notSupported):
		reply.Status = "unsupported"
		reply.Reason = notSupported.reason
	case err != nil:
		reply.Status = "error"
		reply.Reason = err.Error()
	default:
		reply.Status = "ok"
		reply.Findings = findings
		reply.Note = inertPredicateNote(&parsed.Golden)
	}
	return reply
}

// replayGolden returns the findings as JSON.stringify would write them: keys in order, undefined values left out, the
// paths of the fixture's own root in the form the golden has.
func replayGolden(golden *fixtureGolden) ([]json.RawMessage, error) {
	if len(golden.VirtualFiles) > 0 {
		return nil, unsupported("the golden has virtual script files (Vue or Svelte blocks)")
	}
	pillar := fixturePillars[golden.Checker]
	if pillar == "" || rule.AnalyzerFor(pillar) == nil {
		return nil, unsupported("the %s analyzer is not registered in the Go engine", golden.Checker)
	}
	layout := newFixtureLayout(golden)
	var findings []*rule.Finding
	var err error
	switch golden.Entry {
	case "analyzeFile":
		findings, err = replayAnalyzeFile(golden, layout, pillar)
	case "scanWithFixes", "verifyFix.scanProject", "analyzeSources", "analyzeSources.attachSiteFixes":
		findings, err = replayScan(golden, layout)
	default:
		findings, err = replayDirect(golden, layout, pillar)
	}
	if err != nil {
		return nil, err
	}
	encoded := make([]json.RawMessage, 0, len(findings))
	for _, finding := range findings {
		text, err := finding.Object.MarshalJSON()
		if err != nil {
			return nil, err
		}
		encoded = append(encoded, json.RawMessage(layout.restore(string(text))))
	}
	return encoded, nil
}

// fixtureLayout places a golden's files in an in-memory file system. A root the compiler cannot address (the Windows
// device path `\\.\nul\vfs\...` of Node's memory file system) is moved to a plain POSIX path and moved back in the
// findings.
type fixtureLayout struct {
	original string // the golden's root, with forward slashes
	root     string // where the files live
}

var deviceRoot = regexp.MustCompile(`^//[^/]+/[^/]+`)

func newFixtureLayout(golden *fixtureGolden) *fixtureLayout {
	if golden.Root == "" {
		return &fixtureLayout{original: fixtureStandaloneRoot, root: fixtureStandaloneRoot}
	}
	original := tspath.RemoveTrailingDirectorySeparator(tspath.NormalizeSlashes(golden.Root))
	root := original
	if strings.HasPrefix(root, "//") {
		root = deviceRoot.ReplaceAllString(root, "")
	}
	return &fixtureLayout{original: original, root: root}
}

func (layout *fixtureLayout) absolute(name string) string {
	return tspath.NormalizePath(layout.root + "/" + tspath.NormalizeSlashes(name))
}

// mapOriginal moves an absolute path the golden recorded below its root.
func (layout *fixtureLayout) mapOriginal(name string) string {
	normalized := tspath.NormalizeSlashes(name)
	if len(normalized) > len(layout.original) && strings.EqualFold(normalized[:len(layout.original)+1], layout.original+"/") {
		return layout.root + normalized[len(layout.original):]
	}
	return normalized
}

func (layout *fixtureLayout) restore(text string) string {
	if layout.root == layout.original {
		return text
	}
	return strings.ReplaceAll(text, layout.root+"/", layout.original+"/")
}

// fixtureScan is the scan a golden's policy asks for.
func fixtureScan(layout *fixtureLayout, fileSystem *scanFS, policy map[string]json.RawMessage) (*rule.Scan, error) {
	scan := &rule.Scan{CurrentDirectory: layout.root, FS: fileSystem}
	fileSystem.scan = scan
	for key, value := range policy {
		if bytes.Contains(value, []byte(`"$function"`)) {
			return nil, unsupported("the policy carries the function %s, whose observed calls cannot be replayed", key)
		}
	}
	if len(policy) > 0 {
		scan.Policy = &rule.Policy{Data: policy}
	}
	return scan, nil
}

// fixtureFiles is the in-memory tree: the golden's files below the root and, for a root on a real drive, an empty
// package.json when the golden has none, so that the project root is the fixture root as the checkout's own markers
// made it in the JavaScript tests. A root in Node's memory file system (a device path) has no marker unless the golden
// writes one: its tests rely on that.
func fixtureFiles(golden *fixtureGolden, layout *fixtureLayout, renames map[string]string) (map[string]string, error) {
	files := make(map[string]string, len(golden.Files)+1)
	for name, text := range golden.Files {
		if renamed, ok := renames[name]; ok {
			name = renamed
		}
		path := layout.absolute(name)
		if _, taken := files[path]; taken {
			return nil, unsupported("two golden files map to %s", path)
		}
		files[path] = text
	}
	if _, has := files[layout.absolute("package.json")]; !has && !strings.HasPrefix(layout.original, "//") {
		files[layout.absolute("package.json")] = "{}"
	}
	return files, nil
}

func newFixtureFS(files map[string]string) *scanFS {
	return newScanFS(bundled.WrapFS(vfstest.FromMap(files, false)))
}

// fixtureOptions converts the compiler options the exporter recorded (TypeScript's enum numbers, which typescript-go
// shares) and names the first one it does not know.
func fixtureOptions(layout *fixtureLayout, compiler map[string]json.RawMessage) (*core.CompilerOptions, error) {
	options := &core.CompilerOptions{NoEmit: core.TSTrue}
	keys := make([]string, 0, len(compiler))
	for key := range compiler {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		raw := compiler[key]
		var number int
		var flag bool
		var names []string
		isNumber := json.Unmarshal(raw, &number) == nil
		isFlag := json.Unmarshal(raw, &flag) == nil
		isNames := json.Unmarshal(raw, &names) == nil
		tristate := core.TSFalse
		if flag {
			tristate = core.TSTrue
		}
		switch {
		case key == "target" && isNumber:
			options.Target = core.ScriptTarget(number)
		case key == "module" && isNumber:
			options.Module = core.ModuleKind(number)
		case key == "moduleResolution" && isNumber:
			options.ModuleResolution = core.ModuleResolutionKind(number)
		case key == "jsx" && isNumber:
			options.Jsx = core.JsxEmit(number)
		case key == "strict" && isFlag:
			options.Strict = tristate
		case key == "strictNullChecks" && isFlag:
			options.StrictNullChecks = tristate
		case key == "allowJs" && isFlag:
			options.AllowJs = tristate
		case key == "checkJs" && isFlag:
			options.CheckJs = tristate
		case key == "skipLibCheck" && isFlag:
			options.SkipLibCheck = tristate
		case key == "esModuleInterop" && isFlag:
			options.ESModuleInterop = tristate
		case key == "noEmit":
		case key == "types" && isNames:
			options.Types = append([]string{}, names...)
		case key == "lib" && isNames:
			options.Lib = names
		case key == "ignoreDeprecations", key == "scriptKind", key == "parentNodes":
			// Not options of the program: the deprecation switch is a TypeScript 6 migration aid, the others describe
			// how the test parsed a bare file.
		case parseRecordedOption(layout, options, key, raw):
		default:
			return nil, unsupported("compiler option %s=%s is not modelled", key, string(raw))
		}
	}
	// What the planner does to a config's options before it builds the program (applyPlannedSettings in load.go).
	withoutEmitOptions(options)
	withoutBaseUrl(options)
	return options, nil
}

// buildFixtureProgram is load of load.go for an in-memory tree.
func buildFixtureProgram(scan *rule.Scan, fileSystem *scanFS, options *core.CompilerOptions, rootNames []string) (*rule.Program, func(), error) {
	jobSystem := newJobFS(fileSystem, nil)
	host := &programHost{
		currentDirectory:  scan.CurrentDirectory,
		fs:                jobSystem,
		libPath:           bundled.LibPath(),
		parses:            &sharedParses{},
		workspacePackages: map[string]string{},
		workspaceEntries:  &workspaceEntries{fs: jobSystem},
	}
	commandLine := tsoptions.NewParsedCommandLine(options, rootNames, tspath.ComparePathsOptions{CurrentDirectory: scan.CurrentDirectory})
	checkers := 1
	options.Checkers = &checkers
	program := compiler.NewProgram(compiler.ProgramOptions{Config: commandLine, Host: host, SingleThreaded: core.TSFalse})
	if program == nil {
		return nil, nil, errors.New("the program was not created")
	}
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(context.Background())
	built := &rule.Program{Scan: scan, TS: program, Checker: typeChecker, Options: program.Options(), FS: jobSystem}
	jobSystem.program = built
	untrack := built.Track()
	return built, func() {
		untrack()
		release()
	}, nil
}

func fixtureSourceFile(program *rule.Program, name string) (*ast.SourceFile, error) {
	file := program.TS.GetSourceFile(name)
	if file == nil {
		return nil, fmt.Errorf("the target %s is not a file of the program", name)
	}
	return file, nil
}

// replayAnalyzeFile is analyzeFile(program, sourceFile, policy) of lib/<checker>/analyze.ts.
func replayAnalyzeFile(golden *fixtureGolden, layout *fixtureLayout, pillar string) ([]*rule.Finding, error) {
	options, err := fixtureOptions(layout, golden.Compiler)
	if err != nil {
		return nil, err
	}
	files, err := fixtureFiles(golden, layout, nil)
	if err != nil {
		return nil, err
	}
	fileSystem := newFixtureFS(files)
	scan, err := fixtureScan(layout, fileSystem, golden.Policy)
	if err != nil {
		return nil, err
	}
	rootNames := make([]string, 0, len(golden.RootNames))
	for _, name := range golden.RootNames {
		rootNames = append(rootNames, layout.absolute(name))
	}
	program, release, err := buildFixtureProgram(scan, fileSystem, options, rootNames)
	if err != nil {
		return nil, err
	}
	defer release()
	file, err := fixtureSourceFile(program, layout.absolute(golden.Target))
	if err != nil {
		return nil, err
	}
	findings, failure := analyzeFile(rule.AnalyzerFor(pillar), scan, program, file)
	if failure != "" {
		return nil, fmt.Errorf("the %s analyzer failed on %s: %s", pillar, file.FileName(), failure)
	}
	if pillar == "performance" {
		// The sort at the end of analyzeFile of lib/performance/analyze.ts, which the scan leaves to Node.
		sort.SliceStable(findings, func(left, right int) bool { return compareByPosition(findings[left], findings[right]) < 0 })
	}
	return findings, nil
}

func compareByPosition(left *rule.Finding, right *rule.Finding) int {
	if byLine := left.Line() - right.Line(); byLine != 0 {
		return byLine
	}
	if byColumn := left.Column() - right.Column(); byColumn != 0 {
		return byColumn
	}
	return jskit.LocaleCompare(left.RuleID(), right.RuleID())
}

// compareFindings is compareFindings of lib/performance/analysis/source-inputs.ts.
func compareFindings(left *rule.Finding, right *rule.Finding) int {
	if byFile := jskit.LocaleCompare(left.File(), right.File()); byFile != 0 {
		return byFile
	}
	return compareByPosition(left, right)
}

// sourcePillarOf is sourcePillarOf of lib/shared/rule-registry.ts: a reliability rule keeps its pillar whichever
// analyzer reports it.
func sourcePillarOf(scan *rule.Scan, ruleID string, analyzerPillar string) string {
	if scan.ReliabilityRules[ruleID] {
		return standalonePillar
	}
	return analyzerPillar
}

// replayScan runs the planned programs of a project scan: every analyzer of the plan on every target.
func replayScan(golden *fixtureGolden, layout *fixtureLayout) ([]*rule.Finding, error) {
	if len(golden.Config.Programs) == 0 {
		return nil, unsupported("the %s golden records no planned program", golden.Entry)
	}
	if golden.Config.Comments {
		return nil, unsupported("the scan reads review comments (config.comments)")
	}
	ported := map[string]bool{}
	for _, ruleID := range rule.PortedRules() {
		ported[ruleID] = true
	}
	planned := map[string]bool{}
	for _, plan := range golden.Config.Programs {
		for _, target := range plan.Targets {
			planned[strings.ToLower(layout.mapOriginal(target))] = true
		}
	}
	reliabilityRules := map[string]bool{}
	for _, finding := range golden.Expected {
		var ruleID, file, pillar string
		_ = json.Unmarshal(finding["ruleId"], &ruleID)
		_ = json.Unmarshal(finding["file"], &file)
		_ = json.Unmarshal(finding["pillar"], &pillar)
		if pillar == standalonePillar {
			reliabilityRules[ruleID] = true
		}
		if !ported[ruleID] {
			continue
		}
		if _, hasFix := finding["fix"]; hasFix {
			return nil, unsupported("the expected %s finding carries a fix, which the Node fix pass attaches", ruleID)
		}
		if file != "" && !planned[strings.ToLower(layout.mapOriginal(file))] {
			return nil, unsupported("the expected %s finding is in a file no planned program holds (the standalone sweep, whose files Node lists)", ruleID)
		}
	}
	files, err := fixtureFiles(golden, layout, nil)
	if err != nil {
		return nil, err
	}
	var all []*rule.Finding
	for _, plan := range golden.Config.Programs {
		options, err := fixtureOptions(layout, plan.Compiler)
		if err != nil {
			return nil, err
		}
		fileSystem := newFixtureFS(files)
		scan, err := fixtureScan(layout, fileSystem, golden.Policy)
		if err != nil {
			return nil, err
		}
		// The registry of rule pillars stays in Node; the golden's own findings say which rules it files under reliability.
		scan.ReliabilityRules = reliabilityRules
		found, err := replayPlannedProgram(layout, scan, fileSystem, options, &plan)
		if err != nil {
			return nil, err
		}
		all = append(all, found...)
	}
	sort.SliceStable(all, func(left, right int) bool { return compareFindings(all[left], all[right]) < 0 })
	return all, nil
}

func replayPlannedProgram(layout *fixtureLayout, scan *rule.Scan, fileSystem *scanFS, options *core.CompilerOptions, plan *fixtureProgramPlan) ([]*rule.Finding, error) {
	rootNames := make([]string, 0, len(plan.RootNames))
	for _, name := range plan.RootNames {
		rootNames = append(rootNames, layout.mapOriginal(name))
	}
	program, release, err := buildFixtureProgram(scan, fileSystem, options, rootNames)
	if err != nil {
		return nil, err
	}
	defer release()
	var found []*rule.Finding
	for _, target := range plan.Targets {
		if !isSourceInput(target) {
			continue
		}
		file, err := fixtureSourceFile(program, layout.mapOriginal(target))
		if err != nil {
			return nil, err
		}
		for _, pillar := range plan.Analyzers {
			analyzer := rule.AnalyzerFor(pillar)
			if analyzer == nil {
				continue
			}
			findings, failure := analyzeFile(analyzer, scan, program, file)
			if failure != "" {
				return nil, fmt.Errorf("the %s analyzer failed on %s: %s", pillar, file.FileName(), failure)
			}
			if len(plan.Analyzers) > 1 {
				// scanProgram stamps every finding of a scan with more than one analyzer (sourcePillarOf).
				for _, finding := range findings {
					finding.Set("pillar", sourcePillarOf(scan, finding.RuleID(), pillar))
				}
			}
			found = append(found, findings...)
		}
	}
	return found, nil
}

// replayDirect calls one file entry, as a test that imports the TypeScript function does.
func replayDirect(golden *fixtureGolden, layout *fixtureLayout, pillar string) ([]*rule.Finding, error) {
	targets, err := directEntries(golden, pillar)
	if err != nil {
		return nil, err
	}
	entry := targets[0].entry
	if entry.Node != nil {
		return replayDirectNode(golden, layout, pillar, targets)
	}
	hasChecker := false
	arguments := map[string]json.RawMessage{}
	for key, value := range golden.Policy {
		switch {
		case key == "hasChecker":
			_ = json.Unmarshal(value, &hasChecker)
		case entry.Direct != nil:
			arguments[key] = value
		case key == "isGenerated":
			var generated bool
			_ = json.Unmarshal(value, &generated)
			if generated {
				return nil, unsupported("the Go %s entry has no isGenerated argument", golden.Entry)
			}
		default:
			return nil, unsupported("the argument %s=%s of %s is not modelled", key, string(value), golden.Entry)
		}
	}
	if !hasChecker && !entry.Standalone && entry.Direct == nil {
		return nil, unsupported("the golden calls %s without a checker, which the Go entry does not support", golden.Entry)
	}
	if tspath.IsRootedDiskPath(golden.ReportedAs) {
		return nil, unsupported("reportedAs %s is absolute", golden.ReportedAs)
	}
	// The entries report the file below the project root, so the target is placed where that is the name the test passed.
	renames := map[string]string{}
	target := golden.Target
	if golden.ReportedAs != "" && golden.ReportedAs != golden.Target {
		renames[golden.Target] = golden.ReportedAs
		target = golden.ReportedAs
	}
	files, err := fixtureFiles(golden, layout, renames)
	if err != nil {
		return nil, err
	}
	options, err := fixtureOptions(layout, golden.Compiler)
	if err != nil {
		return nil, err
	}
	fileSystem := newFixtureFS(files)
	scan, err := fixtureScan(layout, fileSystem, nil)
	if err != nil {
		return nil, err
	}
	var program *rule.Program
	var file *ast.SourceFile
	if hasChecker {
		rootNames := make([]string, 0, len(golden.RootNames))
		for _, name := range golden.RootNames {
			if renamed, ok := renames[name]; ok {
				name = renamed
			}
			rootNames = append(rootNames, layout.absolute(name))
		}
		var release func()
		program, release, err = buildFixtureProgram(scan, fileSystem, options, rootNames)
		if err != nil {
			return nil, err
		}
		defer release()
		if file, err = fixtureSourceFile(program, layout.absolute(target)); err != nil {
			return nil, err
		}
	} else {
		file = parseFixtureFile(golden, layout.absolute(target), files[layout.absolute(target)])
	}
	context := rule.NewContext(scan, program, file, pillar)
	if entry.Direct != nil {
		entry.Direct(context, arguments)
	} else {
		entry.File(context)
	}
	return context.Findings(), nil
}

// parseFixtureFile is ts.createSourceFile for a test that has no program.
func parseFixtureFile(golden *fixtureGolden, name string, text string) *ast.SourceFile {
	scriptKind := core.GetScriptKindFromFileName(name)
	switch {
	case golden.ScriptKind != nil:
		scriptKind = core.ScriptKind(*golden.ScriptKind)
	case golden.Compiler["scriptKind"] != nil:
		var number int
		if json.Unmarshal(golden.Compiler["scriptKind"], &number) == nil {
			scriptKind = core.ScriptKind(number)
		}
	}
	options := ast.SourceFileParseOptions{FileName: name, Path: tspath.ToPath(name, "/", false)}
	return parser.ParseSourceFile(options, text, scriptKind)
}
