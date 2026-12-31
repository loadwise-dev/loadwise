package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/a11y"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// The fixture command replays the JavaScript engine's recorded rule tests ("goldens") through the Go engine. It reads
// one JSON line per golden, {"path": ..., "golden": {...}}, and answers one line per golden:
// {"path", "status": "ok"|"unsupported"|"error", "reason"?, "findings": [...]}. The findings are the Go engine's, in
// the order and with the keys the scan would report them; comparing them with the golden is the driver's job.
//
// What a golden's entry names decides how it is replayed:
//   - analyzeFile: the analyzer of the golden's checker runs on the target file of an in-memory program.
//   - scanWithFixes, verifyFix.scanProject and analyzeSources: the same for every target of every program the scan
//     planned, with the findings of all programs sorted like the scan's compareFindings.
//   - a file entry of the reliability analyzer (checkSwallowedErrors): only that entry runs, on a program or, for
//     hasChecker false, on a bare parsed file, as the test called the TypeScript function directly.
//   - a node entry (checkRedisCall): only that entry runs, on every node of the target its hook accepts, and the
//     findings are the raw reports (fixture_direct.go).
//   - any other entry a unit registered with rule.RegisterDirect (checkDockerfile, checkSecrets, checkMarkup, ...): the
//     function gets the recorded files, cwd and arguments (fixture_registered.go).
//
// The scan runs in the recorded working directory (the checkout the goldens were exported from, so that traces name
// `test/performance/virtual-project/main.ts` as the JavaScript tests saw it), over the golden's own files plus the
// real-disk files the exporter recorded for its root. A policy function (ruleOptions, isRuleEnabled,
// performanceRuleEnabled) answers from the calls the test observed (fixture_policy.go). Vue and Svelte script blocks
// are virtual files of the program, and their findings move to the component as Node's toComponentFinding does.
//
// Everything else is reported as unsupported with the reason, which names the entry.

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
	CustomAnalyzers []string             `json:"customAnalyzers"`
	ProgramView     string               `json:"programView"`
	Analyzers       []string             `json:"analyzers"`
	Files           []string             `json:"files"`
	Snapshot        json.RawMessage      `json:"snapshot"`
	Comments        bool                 `json:"comments"`
	Migrations      bool                 `json:"migrations"`
	Programs        []fixtureProgramPlan `json:"programs"`
	// Checks are the modules a createAnalyzer golden passed: per module, the names of its check functions by
	// ts.SyntaxKind name ("" for an anonymous function).
	Checks []map[string][]string `json:"checks"`
}

type fixtureGolden struct {
	ReplayedResult json.RawMessage            `json:"-"`
	MaintConfig    map[string]json.RawMessage `json:"maintConfig"`
	Checker        string                     `json:"checker"`
	Entry          string                     `json:"entry"`
	Compiler       map[string]json.RawMessage `json:"compiler"`
	Policy         map[string]json.RawMessage `json:"policy"`
	Config         fixtureConfig              `json:"config"`
	// StoredChecker is the checker the golden is filed under (the analyzer that ran can be another).
	StoredChecker string `json:"storedChecker"`
	Root          string `json:"root"`
	// Cwd is process.cwd() of the JavaScript test, DiskFiles the real-disk files below Root that Files lacks.
	Cwd          string                       `json:"cwd"`
	DiskFiles    map[string]string            `json:"diskFiles"`
	RootNames    []string                     `json:"rootNames"`
	Target       string                       `json:"target"`
	ReportedAs   string                       `json:"reportedAs"`
	Files        map[string]string            `json:"files"`
	VirtualFiles map[string]string            `json:"virtualFiles"`
	ScriptKind   *int                         `json:"scriptKind"`
	Expected     []map[string]json.RawMessage `json:"expected"`
	RuleIDs      []string                     `json:"ruleIds"`
}

type fixtureReply struct {
	Result json.RawMessage `json:"result,omitempty"`
	Path   string          `json:"path"`
	Status string          `json:"status"`
	Reason string          `json:"reason,omitempty"`
	// Note says in what the replay of a passing or failing golden differs from the recorded test.
	Note     string            `json:"note,omitempty"`
	Findings []json.RawMessage `json:"findings"`
}

var fixturePillars = map[string]string{"perf": "performance", "rel": "reliability", "sec": "security", "a11y": "accessibility"}

// RunFixtures answers the fixture command: one reply line per golden line, until the input ends.
// Like Run, it requires exclusive use of the engine process.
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
	case errors.As(asUnsupported(err), &notSupported):
		reply.Status = "unsupported"
		reply.Reason = notSupported.reason
	case err != nil:
		reply.Status = "error"
		reply.Reason = err.Error()
	default:
		reply.Status = "ok"
		reply.Findings = findings
		reply.Result = parsed.Golden.ReplayedResult
		reply.Note = inertPredicateNote(&parsed.Golden)
	}
	return reply
}

// replayGolden returns the findings as JSON.stringify would write them: keys in order, undefined values left out, the
// paths of the fixture's own root in the form the golden has.
func replayGolden(golden *fixtureGolden) ([]json.RawMessage, error) {
	if golden.Checker == "maint" {
		return replayMaint(golden, newFixtureLayout(golden))
	}
	pillar := fixturePillars[golden.Checker]
	registered := registeredDirect(golden)
	if registered == nil && (pillar == "" || rule.AnalyzerFor(pillar) == nil) {
		return nil, unsupported("the entry %s of the %s checker is not ported (no analyzer of that checker is registered and no direct function)", golden.Entry, golden.Checker)
	}
	layout := newFixtureLayout(golden)
	var findings []*rule.Finding
	var err error
	switch golden.Entry {
	case "analyzeFile", "scanWithFixes", "verifyFix.scanProject", "analyzeSources", "analyzeSources.attachSiteFixes":
		if pillar == "" || rule.AnalyzerFor(pillar) == nil {
			return nil, unsupported("the %s analyzer is not registered in the Go engine", golden.Checker)
		}
	}
	switch golden.Entry {
	case "checkStandaloneFile":
		findings, err = replayStandaloneFile(golden, layout)
	case "analyzeFile":
		findings, err = replayAnalyzeFile(golden, layout, pillar)
	case "createAnalyzer":
		findings, err = replayCreateAnalyzer(golden, layout)
	case "scanWithFixes", "verifyFix.scanProject", "analyzeSources", "analyzeSources.attachSiteFixes":
		if golden.Entry == "verifyFix.scanProject" && golden.Checker == markupA11y && len(golden.Config.Programs) == 0 && strings.HasSuffix(strings.ToLower(golden.Target), ".html") {
			findings, err = replayVerifiedHTML(golden, layout)
		} else {
			findings, err = replayScan(golden, layout)
		}
	default:
		if registered != nil {
			findings, err = replayRegisteredDirect(golden, layout, registered)
		} else {
			findings, err = replayDirect(golden, layout, pillar)
		}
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
		moved := layout.restore(string(text))
		if len(golden.VirtualFiles) > 0 {
			moved = moveToComponents(moved)
		}
		encoded = append(encoded, json.RawMessage(moved))
	}
	return encoded, nil
}

// fixtureLayout places a golden's files in an in-memory file system. A root the compiler cannot address (the Windows
// device path `\\.\nul\vfs\...` of Node's memory file system) is moved to a plain POSIX path and moved back in the
// findings.
type fixtureLayout struct {
	original string // the golden's root, with forward slashes
	root     string // where the files live
	cwd      string // the scan's working directory: the recorded one, else the root
	// relocated says the root is the directory of an absolute reportedAs, not the root the golden recorded.
	relocated bool
	// prefix is where the golden's own relative names sit below the root: a test that names its file project-relative
	// (reportedAs "src/api.ts") recorded the file's own directory as the root.
	prefix string
	// reportedRaw is an absolute reportedAs as the test wrote it (backslashes), which the finding repeats verbatim.
	reportedRaw string
}

var climbToDevice = regexp.MustCompile(`(\.\./)+/?/\./nul`)

var deviceRoot = regexp.MustCompile(`^//[^/]+/[^/]+`)

func newFixtureLayout(golden *fixtureGolden) *fixtureLayout {
	layout := &fixtureLayout{original: fixtureStandaloneRoot, root: fixtureStandaloneRoot}
	root := tspath.NormalizeSlashes(golden.Root)
	if target := tspath.NormalizeSlashes(golden.Target); root == "" && deviceRoot.MatchString(target) {
		// Direct tests on a bare source file only record an absolute device path.
		root = tspath.GetDirectoryPath(target)
		if golden.ReportedAs == "" && strings.Contains(golden.Target, "\\") {
			layout.reportedRaw = golden.Target
		}
	}
	if root != "" {
		layout.original = tspath.RemoveTrailingDirectorySeparator(root)
		layout.root = layout.original
		if strings.HasPrefix(layout.root, "//") {
			layout.root = deviceRoot.ReplaceAllString(layout.root, "")
		}
		if layout.original == "." {
			// A program on relative file names: the files live below the standalone root, the findings name them relative.
			layout.root = fixtureStandaloneRoot
		}
	}
	// A test that names its file relative (reportedAs) ran in a program whose files were relative to its working
	// directory, so that is the root; the others ran in the checkout.
	if reported := tspath.NormalizeSlashes(golden.ReportedAs); tspath.IsRootedDiskPath(reported) {
		// The test's file lives where reportedAs says, in a directory other than the root it recorded: that directory
		// is the project the replay builds, so the name the finding carries is the one the test saw.
		if _, below := layout.belowRoot(reported); !below {
			layout.relocated = true
			layout.original = tspath.GetDirectoryPath(reported)
			layout.root = layout.original
			if strings.HasPrefix(layout.root, "//") {
				layout.root = deviceRoot.ReplaceAllString(layout.root, "")
			}
		}
	}
	if directory := tspath.GetDirectoryPath(tspath.NormalizeSlashes(golden.ReportedAs)); directory != "" && !tspath.IsRootedDiskPath(directory) &&
		strings.HasPrefix(layout.original, "//") && strings.HasSuffix(strings.ToLower(layout.original), "/"+strings.ToLower(directory)) {
		layout.original = layout.original[:len(layout.original)-len(directory)-1]
		layout.root = deviceRoot.ReplaceAllString(layout.original, "")
		layout.prefix = directory + "/"
	}
	if strings.Contains(golden.ReportedAs, "\\") && tspath.IsRootedDiskPath(golden.ReportedAs) {
		layout.reportedRaw = golden.ReportedAs
	}
	layout.cwd = layout.root
	if golden.Cwd != "" && (golden.ReportedAs == "" || tspath.IsRootedDiskPath(golden.ReportedAs)) {
		layout.cwd = tspath.RemoveTrailingDirectorySeparator(tspath.NormalizeSlashes(golden.Cwd))
		if strings.HasPrefix(layout.cwd, "//") {
			layout.cwd = deviceRoot.ReplaceAllString(layout.cwd, "")
		}
	}
	return layout
}

func (layout *fixtureLayout) absolute(name string) string {
	if tspath.IsRootedDiskPath(tspath.NormalizeSlashes(name)) {
		return tspath.NormalizePath(layout.mapOriginal(name))
	}
	return tspath.NormalizePath(layout.root + "/" + layout.prefix + tspath.NormalizeSlashes(name))
}

// mapOriginal moves an absolute path the golden recorded below its root.
func (layout *fixtureLayout) mapOriginal(name string) string {
	normalized := tspath.NormalizeSlashes(name)
	if len(normalized) > len(layout.original) && strings.EqualFold(normalized[:len(layout.original)+1], layout.original+"/") {
		return layout.root + normalized[len(layout.original):]
	}
	return normalized
}

// belowRoot is the name of an absolute path the golden recorded below its root, relative to the root.
func (layout *fixtureLayout) belowRoot(name string) (string, bool) {
	moved := layout.mapOriginal(name)
	if len(moved) > len(layout.root) && strings.HasPrefix(moved, layout.root+"/") {
		return moved[len(layout.root)+1:], true
	}
	return "", false
}

func (layout *fixtureLayout) restore(text string) string {
	if strings.HasPrefix(layout.root, "/vfs/") && strings.HasSuffix(layout.original, layout.root) {
		// A schema or manifest can be in a sibling folder on the same virtual device.
		device := strings.TrimSuffix(layout.original, layout.root)
		text = strings.ReplaceAll(text, "/vfs/", device+"/vfs/")
		// Where the recorded cwd is on the same device as the files, a path between them comes out relative.
		text = climbToDevice.ReplaceAllString(text, "//./nul")
	} else if layout.original == "." {
		text = strings.ReplaceAll(text, layout.root+"/", "")
	} else if layout.root != layout.original {
		text = strings.ReplaceAll(text, layout.root+"/", layout.original+"/")
	}
	if layout.reportedRaw != "" {
		// The test passed its file name with backslashes and the finding repeats it; JSON writes each as \\.
		text = strings.ReplaceAll(text, jsonEscaped(tspath.NormalizeSlashes(layout.reportedRaw)), jsonEscaped(layout.reportedRaw))
	}
	return text
}

// jsonEscaped is the text as it appears between the quotes of a JSON string.
func jsonEscaped(text string) string {
	encoded, _ := json.Marshal(text)
	return string(encoded[1 : len(encoded)-1])
}

// fixtureScan is the scan a golden's policy asks for.
func fixtureScan(layout *fixtureLayout, fileSystem *scanFS, config fixtureConfig, policy map[string]json.RawMessage) (*rule.Scan, error) {
	// SQL rule tests load the parser in their setup. The Go parser stays lazy until a statement is read.
	scan := &rule.Scan{CurrentDirectory: layout.cwd, FS: fileSystem, Snapshot: config.Snapshot, SQLParser: true}
	fileSystem.scan = scan
	if config.ProgramView == "noSourceList" {
		a11y.WithoutSourceList.InScan(scan, func() bool { return true })
	}
	if len(policy) > 0 {
		replayed, err := replayedPolicy(layout, policy)
		if err != nil {
			return nil, err
		}
		scan.Policy = replayed
	}
	return scan, nil
}

// The checkout's own markers scope tests below its working directory. External
// and virtual projects can be deliberately markerless, so only trust captured files there.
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
	// What the test read from the real disk below the root and the golden's own snapshot lacks (the project marker).
	for name, text := range golden.DiskFiles {
		if layout.relocated {
			break // they belong to the root the golden recorded
		}
		path := layout.absolute(name)
		if _, taken := files[path]; !taken {
			files[path] = text
		}
	}
	inCheckout := golden.Cwd == "" || tspath.ContainsPath(tspath.NormalizeSlashes(golden.Cwd), layout.original, tspath.ComparePathsOptions{})
	if inCheckout && !strings.HasPrefix(layout.original, "//") && !hasManifestAtOrAbove(files, layout.root) {
		files[layout.absolute("package.json")] = "{}"
	}
	return files, nil
}

func hasManifestAtOrAbove(files map[string]string, directory string) bool {
	for {
		if _, has := files[tspath.CombinePaths(directory, "package.json")]; has {
			return true
		}
		parent := tspath.GetDirectoryPath(directory)
		if parent == directory {
			return false
		}
		directory = parent
	}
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
	slices.Sort(keys)
	booleanOptions := []string{"strict", "strictNullChecks", "allowJs", "checkJs", "skipLibCheck", "esModuleInterop"}
	for _, key := range keys {
		raw := compiler[key]
		var number int
		var flag bool
		var names []string
		isNumber := json.Unmarshal(raw, &number) == nil
		isFlag := json.Unmarshal(raw, &flag) == nil
		isNames := json.Unmarshal(raw, &names) == nil
		switch {
		case key == "target" && isNumber:
			options.Target = core.ScriptTarget(number)
		case key == "module" && isNumber:
			options.Module = core.ModuleKind(number)
		case key == "moduleResolution" && isNumber:
			options.ModuleResolution = core.ModuleResolutionKind(number)
		case key == "jsx" && isNumber:
			options.Jsx = core.JsxEmit(number)
		case isFlag && slices.Contains(booleanOptions, key):
			tsoptions.ParseCompilerOptions(key, flag, options)
		case key == "noEmit":
		case key == "types" && isNames:
			options.Types = append([]string{}, names...)
		case key == "lib" && isNames:
			options.Lib = names
		case key == "ignoreDeprecations", key == "scriptKind", key == "parentNodes":
			// Not options of the program: the deprecation switch is a TypeScript 6 migration aid, the others describe
			// how the test parsed a bare file.
		case key == "jsDocParsingMode":
			// typescript-go always parses JSDoc in full; the TypeScript 6 option only trims what the parser keeps.
		case parseRecordedOption(layout, options, key, raw):
		default:
			return nil, unsupported("compiler option %s=%s is not modelled", key, string(raw))
		}
	}
	// What the planner does to a config's options before it builds the program (applyPlannedSettings in load.go).
	withoutEmitOptions(options)
	return options, nil
}

// buildFixtureProgram is load of load.go for an in-memory tree.
func buildFixtureProgram(scan *rule.Scan, fileSystem *scanFS, options *core.CompilerOptions, rootNames []string, virtualScripts [][2]string) (*rule.Program, func(), error) {
	loaded, release, err := loadFixtureProgram(scan, fileSystem, options, rootNames, virtualScripts)
	if err != nil {
		return nil, nil, err
	}
	return loaded.program, release, nil
}

// loadFixtureProgram is buildFixtureProgram with what forking the program for shards needs.
func loadFixtureProgram(scan *rule.Scan, fileSystem *scanFS, options *core.CompilerOptions, rootNames []string, virtualScripts [][2]string) (*loadedProgram, func(), error) {
	jobSystem := newJobFS(fileSystem, virtualScripts)
	host := &programHost{
		currentDirectory:  scan.CurrentDirectory,
		fs:                jobSystem,
		libPath:           bundled.LibPath(),
		parses:            &sharedParses{},
		workspacePackages: map[string]string{},
		workspaceEntries:  &workspaceEntries{fs: jobSystem},
	}
	host.withoutBaseUrl(options)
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
	return &loadedProgram{program: built, fs: jobSystem, host: host}, func() {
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

// replayAnalyzeFile runs the analyzer of the golden's checker on its target file.
func replayAnalyzeFile(golden *fixtureGolden, layout *fixtureLayout, pillar string) ([]*rule.Finding, error) {
	return replayAnalyzeFileWith(golden, layout, rule.AnalyzerFor(pillar))
}

// replayAnalyzeFileWith runs `analyzer` like replayAnalyzeFile runs the registered analyzer of the golden's checker.
func replayAnalyzeFileWith(golden *fixtureGolden, layout *fixtureLayout, analyzer *rule.Analyzer) ([]*rule.Finding, error) {
	pillar := analyzer.Pillar
	options, err := fixtureOptions(layout, golden.Compiler)
	if err != nil {
		return nil, err
	}
	files, err := fixtureFiles(golden, layout, nil)
	if err != nil {
		return nil, err
	}
	fileSystem := newFixtureFS(files)
	scan, err := fixtureScan(layout, fileSystem, golden.Config, golden.Policy)
	if err != nil {
		return nil, err
	}
	rootNames := make([]string, 0, len(golden.RootNames))
	for _, name := range golden.RootNames {
		rootNames = append(rootNames, layout.absolute(name))
	}
	program, release, err := buildFixtureProgram(scan, fileSystem, options, rootNames, nil)
	if err != nil {
		return nil, err
	}
	defer release()
	file, err := fixtureSourceFile(program, layout.absolute(golden.Target))
	if err != nil {
		return nil, err
	}
	findings, failure := analyzeFile(analyzer, scan, program, file)
	if failure != "" {
		return nil, fmt.Errorf("the %s analyzer failed on %s: %s", pillar, file.FileName(), failure)
	}
	if pillar == "performance" {
		// Sorts the findings of a file, which the scan leaves to Node.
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

// compareFindings is the order findings are reported in.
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
	if len(golden.Config.CustomAnalyzers) > 0 {
		// A JavaScript test may substitute a callback under the same pillar as a real analyzer.
		return nil, unsupported("the test injects JavaScript analyzer callbacks for %s", strings.Join(golden.Config.CustomAnalyzers, ", "))
	}
	if golden.Config.Migrations {
		return replayMigrationScan(golden, layout)
	}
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
			path := strings.ToLower(layout.mapOriginal(target))
			planned[path] = true
			if component, isScript := componentOfScript(path); isScript {
				planned[component] = true
			}
		}
	}
	standalone := fixtureStandalonePaths(golden, layout, planned)
	hasSchema := planFixtureSchema(golden, layout, planned)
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
		if file != "" && !planned[strings.ToLower(layout.mapOriginal(file))] {
			return nil, unsupported("the expected %s finding is in a file no planned program holds (the standalone sweep, whose files Node lists)", ruleID)
		}
	}
	files, err := fixtureFiles(golden, layout, nil)
	if err != nil {
		return nil, err
	}
	var all []*rule.Finding
	emails := perfanalysis.EmailPrograms()
	reported := map[string]bool{}
	for _, plan := range golden.Config.Programs {
		options, err := fixtureOptions(layout, plan.Compiler)
		if err != nil {
			return nil, err
		}
		fileSystem := newFixtureFS(files)
		scan, err := fixtureScan(layout, fileSystem, golden.Config, golden.Policy)
		if err != nil {
			return nil, err
		}
		// The rule pillar registry is not loaded here; the golden's own findings say which rules it files under reliability.
		scan.ReliabilityRules = reliabilityRules
		planned := plannedProgram{plan: &plan, options: options, scripts: virtualScripts(layout, golden)}
		found, err := replayPlannedProgram(layout, scan, fileSystem, planned, emails)
		if err != nil {
			return nil, err
		}
		all = append(all, notYetReported(found, reported)...)
	}
	if len(standalone) > 0 {
		scan, err := fixtureScan(layout, newFixtureFS(files), golden.Config, golden.Policy)
		if err != nil {
			return nil, err
		}
		scan.ReliabilityRules = reliabilityRules
		for _, path := range standalone {
			all = append(all, checkStandaloneSource(scan, path, files[path]).Findings...)
		}
	}
	if hasSchema {
		found, err := replayFixtureSchema(golden, layout, files)
		if err != nil {
			return nil, err
		}
		all = append(all, found...)
	}
	emails.Clear(all)
	sort.SliceStable(all, func(left, right int) bool { return compareFindings(all[left], all[right]) < 0 })
	return all, nil
}

// notYetReported drops what an earlier program already reported: a scan lists a finding of a file that several
// programs share only once.
func notYetReported(found []*rule.Finding, reported map[string]bool) []*rule.Finding {
	keys := make([]string, len(found))
	kept := make([]*rule.Finding, 0, len(found))
	for index, finding := range found {
		encoded, err := json.Marshal(finding)
		keys[index] = string(encoded)
		if err != nil || !reported[keys[index]] {
			kept = append(kept, finding)
		}
	}
	for _, key := range keys {
		reported[key] = true
	}
	return kept
}

// virtualScripts are the Vue and Svelte script blocks Node extracted, which the program holds as virtual files.
func virtualScripts(layout *fixtureLayout, golden *fixtureGolden) [][2]string {
	names := make([]string, 0, len(golden.VirtualFiles))
	for name := range golden.VirtualFiles {
		names = append(names, name)
	}
	sort.Strings(names)
	scripts := make([][2]string, 0, len(names))
	for _, name := range names {
		scripts = append(scripts, [2]string{layout.absolute(name), golden.VirtualFiles[name]})
	}
	return scripts
}

// componentScriptFile is a Vue or Svelte script block's file name inside a finding's JSON text.
var componentScriptFile = regexp.MustCompile(`[^"]*\.(?:vue|svelte)\.loadwise-script\.tsx?`)

// moveToComponents rewrites the findings' JSON so that the file of a finding, and of the locations of its trace and
// related list, is the component the script was extracted from.
func moveToComponents(text string) string {
	return componentScriptFile.ReplaceAllStringFunc(text, func(name string) string {
		if component, isScript := componentOfScript(name); isScript {
			return component
		}
		return name
	})
}

// plannedProgram is one program of a golden's plan with what it is built from.
type plannedProgram struct {
	plan    *fixtureProgramPlan
	options *core.CompilerOptions
	// scripts are the virtual Vue and Svelte script files the program holds.
	scripts [][2]string
}

func replayPlannedProgram(layout *fixtureLayout, scan *rule.Scan, fileSystem *scanFS, planned plannedProgram, emails *perfanalysis.EmailProgramSet) ([]*rule.Finding, error) {
	plan := planned.plan
	rootNames := make([]string, 0, len(plan.RootNames))
	for _, name := range plan.RootNames {
		rootNames = append(rootNames, layout.mapOriginal(name))
	}
	loaded, release, err := loadFixtureProgram(scan, fileSystem, planned.options, rootNames, planned.scripts)
	if err != nil {
		return nil, err
	}
	defer release()
	program := loaded.program
	if slices.Contains(plan.Analyzers, "performance") {
		emails.Record(program.TS)
	}
	var inputs []programInput
	for _, target := range plan.Targets {
		if !isSourceInput(target) {
			continue
		}
		file, err := fixtureSourceFile(program, layout.mapOriginal(target))
		if err != nil {
			return nil, err
		}
		if _, isScript := componentOfScript(file.FileName()); isScript && len(remainingSyntaxFailures(program.FS, file, program.TS.GetSyntacticDiagnostics(context.Background(), file))) > 0 {
			// addComponentScriptFindings records the component as skipped and analyzes none of its script blocks.
			continue
		}
		inputs = append(inputs, programInput{file: file})
	}
	// Each target's findings, or the failure that stops the replay at it; the targets are analysed in shards as the
	// scan analyses a program's inputs.
	found := make([][]*rule.Finding, len(inputs))
	claims := make([][]any, len(inputs))
	failures := make([]error, len(inputs))
	inShards(loaded, inputs, func(shardProgram *rule.Program, index int) {
		found[index], failures[index] = nil, nil
		defer func() { claims[index] = shardProgram.TakeClaims() }()
		file := inputs[index].file
		for _, pillar := range plan.Analyzers {
			analyzer := rule.AnalyzerFor(pillar)
			if analyzer == nil {
				continue
			}
			findings, failure := analyzeFile(analyzer, scan, shardProgram, file)
			if failure != "" {
				failures[index] = fmt.Errorf("the %s analyzer failed on %s: %s", pillar, file.FileName(), failure)
				return
			}
			if len(plan.Analyzers) > 1 {
				// scanProgram stamps every finding of a scan with more than one analyzer (sourcePillarOf).
				for _, finding := range findings {
					finding.Set("pillar", sourcePillarOf(scan, finding.RuleID(), pillar))
				}
			}
			found[index] = append(found[index], findings...)
		}
	})
	var all []*rule.Finding
	claimed := map[any]bool{}
	for index := range inputs {
		if failures[index] != nil {
			return nil, failures[index]
		}
		all = append(all, unclaimedFindings(found[index], claimed)...)
		for _, key := range claims[index] {
			claimed[key] = true
		}
	}
	return all, nil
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
	// The entries report the file below the project root, so the target is placed where that is the name the test passed.
	// An absolute name below the root is placed there and reported absolute, which is what a working directory outside
	// the root makes of it.
	reportedAs := golden.ReportedAs
	if tspath.IsRootedDiskPath(reportedAs) {
		relative, below := layout.belowRoot(reportedAs)
		if !below {
			return nil, unsupported("reportedAs %s is absolute and outside the root", reportedAs)
		}
		reportedAs = relative
	}
	renames := map[string]string{}
	target := golden.Target
	// Reliability passes the display name separately. Moving the source would break source-relative manifest reads.
	if golden.Checker != "rel" && reportedAs != "" && reportedAs != golden.Target && reportedAs != layout.prefix+golden.Target {
		renames[golden.Target] = reportedAs
		target = reportedAs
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
	scan, err := fixtureScan(layout, fileSystem, golden.Config, nil)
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
		program, release, err = buildFixtureProgram(scan, fileSystem, options, rootNames, nil)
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
	context.ReportedAs = golden.ReportedAs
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
