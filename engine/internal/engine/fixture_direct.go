package engine

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Direct replays: goldens of tests that import one rule function and call it themselves, instead of running the
// analyzer.

// directEntryNames gives the order-table name of a golden entry whose test names the function differently.
var directEntryNames = map[string]string{
	"checkArrayDrain":           "collections/collections#checkCollectionCall:shift",
	"collectPhase5PerfFindings": "request/phase5-rules#checkPhase5PerfNode",
}

// directEntrySuffix is how an order-table name ends for the golden's entry: `#checkRedisCall` for a function name,
// `/backend-mastery#check` for the `backend-mastery.check` a test of a module's `check` export is recorded as.
func directEntrySuffix(entry string) string {
	if module, function, qualified := strings.Cut(entry, "."); qualified {
		return "/" + module + "#" + function
	}
	return "#" + entry
}

// directTarget is one registration of the function a golden calls: the TypeScript analyzer calls some functions from
// several kinds of node, and each such call is an entry of its own hook.
type directTarget struct {
	hook  rule.Hook
	entry *rule.Entry
}

// directEntries finds the registered entries the golden's entry names, as the analyzer's order table spells it,
// ordered by hook.
func directEntries(golden *fixtureGolden, pillar string) ([]directTarget, error) {
	analyzer := rule.AnalyzerFor(pillar)
	exact := directEntryNames[golden.Entry]
	suffix := directEntrySuffix(golden.Entry)
	var targets []directTarget
	for hook, names := range analyzer.Order {
		for _, name := range names {
			if name != exact && (exact != "" || !strings.HasSuffix(name, suffix)) {
				continue
			}
			targets = appendTargetsNamed(targets, hook, name)
		}
	}
	if len(targets) == 0 {
		return nil, unsupported("the entry %s is not ported (or is not modelled as a direct call)", golden.Entry)
	}
	slices.SortFunc(targets, func(left directTarget, right directTarget) int {
		return strings.Compare(string(left.hook), string(right.hook))
	})
	return targets, nil
}

func appendTargetsNamed(targets []directTarget, hook rule.Hook, name string) []directTarget {
	for _, entry := range rule.Entries(hook) {
		if entry.Name == name {
			targets = append(targets, directTarget{hook: hook, entry: entry})
		}
	}
	return targets
}

// The arguments a test of a node entry is recorded with: the fields of the rule context the test built and what the
// test changed in its walk.
const (
	directStrictNullChecks     = "strictNullChecks"
	directVerbatimModuleSyntax = "verbatimModuleSyntax"
	directFireAndForgetNames   = "fireAndForgetNames"
	directIsRepeated           = "isRepeated"
	directIsPackageType        = "isPackageType"
	directPortableTypes        = "portableTypes"
)

// The TypeScript test helpers supply both predicates even when an entry never reads them.
// Keep the warning for new entries until their use of the rule context has been checked.
func usesDirectPredicate(golden *fixtureGolden, name string) bool {
	if golden.Checker != "perf" {
		return true
	}
	switch golden.Entry {
	case "checkArrayDrain", "mongoose-patterns.check", "pure-js-hashing.check", "checkPasswordHashing",
		"checkPrismaRawTemplate", "service-loops.check":
		return false
	case "checkRedisCall":
		return name == directIsRepeated
	case guardQueryEntry, "backend-mastery.check", "collectPhase5PerfFindings":
		return name == directIsPackageType
	}
	return true
}

// inertPredicates names the predicates the test forced to false and the entry can consult.
func inertPredicates(golden *fixtureGolden) []string {
	var inert []string
	for _, name := range []string{directIsRepeated, directIsPackageType} {
		if string(golden.Policy[name]) == "false" && usesDirectPredicate(golden, name) {
			inert = append(inert, name)
		}
	}
	return inert
}

// inertPredicateNote tells the reader of a failing golden that the difference can come from the replay.
func inertPredicateNote(golden *fixtureGolden) string {
	inert := inertPredicates(golden)
	if len(inert) == 0 {
		return ""
	}
	return "the test forces " + strings.Join(inert, " and ") + " to return false. The replay uses the engine's implementation if called"
}

// checkDirectArguments refuses a golden whose test changed something the replay cannot reproduce.
func checkDirectArguments(golden *fixtureGolden, context *rule.Context) error {
	options := context.Program.Options
	for key, value := range golden.Policy {
		text := string(value)
		switch key {
		case directStrictNullChecks:
			if (text == "true") != context.StrictNullChecks() {
				return unsupported("the test set strictNullChecks=%s on its rule context, against the program's options", text)
			}
		case directVerbatimModuleSyntax:
			if (text == "true") != (options.VerbatimModuleSyntax == core.TSTrue) {
				return unsupported("the test set verbatimModuleSyntax=%s on its rule context, against the program's options", text)
			}
		case directFireAndForgetNames:
			if text != "[]" {
				return unsupported("the test passed fireAndForgetNames=%s", text)
			}
		case directIsRepeated, directIsPackageType:
			if text == "true" {
				return unsupported("the test passed a rule context whose %s always answers true", key)
			}
			if golden.Checker == "perf" && text != "false" &&
				!(key == directIsRepeated && text == `"isRepeated"`) &&
				!(key == directIsPackageType && text == `"typeFromPackage"`) {
				return unsupported("the predicate %s=%s of %s is not modelled", key, text, golden.Entry)
			}
		case "watch":
			// Each golden contains the complete program for one refresh. This checks its findings, not reuse of ASTs.
			if golden.Entry != "checkPasswordHashing" || text != "true" {
				return unsupported("unexpected watch option %s for %s", text, golden.Entry)
			}
		case emptyDirectoryListing:
			if golden.Entry != guardQueryEntry || text != "true" {
				return unsupported("unexpected emptyDirectoryListing option %s for %s", text, golden.Entry)
			}
		case "unresolvedIdentifier":
			var identifier string
			if golden.Entry != "mongoose-patterns.check" || json.Unmarshal(value, &identifier) != nil || identifier == "" {
				return unsupported("unexpected unresolvedIdentifier %s for %s", text, golden.Entry)
			}
		case directPortableTypes:
			// The Redis proxy hides the JS method. Go checks the intersection flag directly.
			if text != "false" && !(golden.Entry == "checkRedisCall" && text == "true") {
				return unsupported("the test wrapped the type checker (portableTypes)")
			}
		default:
			return unsupported("the argument %s=%s of %s is not modelled", key, text, golden.Entry)
		}
	}
	return nil
}

// rawReport records what a test's `report` callback received: `{ file, line, column, ruleId, message,
// contextualReason, ...details }`, with the position sourceFile.getLineAndCharacterOfPosition gives.
func rawReport(context *rule.Context, report rule.Report) {
	line, character := tsx.ECMALineAndCharacter(context.File, context.Start(report.Node))
	finding := rule.NewFinding(context.FileName(), line+1, character+1, report.RuleID, report.Message)
	finding.SetIf(report.ContextualReason != "", "contextualReason", report.ContextualReason)
	finding.Assign(report.Details)
	context.Emit(finding)
}

// replayDirectNode calls a node entry on every node of the target its hook accepts, in source order, as a test that
// walks the file and calls the TypeScript function does. The entry's guard is the analyzer's condition for calling
// the function at all, which such a test does not have.
func replayDirectNode(golden *fixtureGolden, layout *fixtureLayout, pillar string, targets []directTarget) ([]*rule.Finding, error) {
	analyzer := rule.AnalyzerFor(pillar)
	if analyzer.Accepts == nil {
		return nil, unsupported("the %s analyzer does not say which nodes %s runs on", pillar, targets[0].hook)
	}
	options, err := fixtureOptions(layout, golden.Compiler)
	if err != nil {
		return nil, err
	}
	files, err := fixtureFiles(golden, layout, nil)
	if err != nil {
		return nil, err
	}
	fileSystem := newFixtureFS(files)
	scan, err := fixtureScan(layout, fileSystem, golden.Config, nil)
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
	context := rule.NewContext(scan, program, file, pillar)
	if err := checkDirectArguments(golden, context); err != nil {
		return nil, err
	}
	listing := wrapGuardListing(golden, program)
	context.Reporter = rawReport
	if len(targets) == 1 && targets[0].entry.Direct != nil {
		targets[0].entry.Direct(context, golden.Policy)
		return context.Findings(), listing.verify()
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		for _, target := range targets {
			if target.entry.Node != nil && analyzer.Accepts(target.hook, node) {
				target.entry.Node(context, node)
			}
		}
	})
	return context.Findings(), listing.verify()
}

// The compiler options the TypeScript API adds to the ones a config can set.
const (
	configFilePathOption = "configFilePath"
	pathsBasePathOption  = "pathsBasePath"
	pathsOption          = "paths"
)

// withFixtureRoot moves every path below the golden's root in a recorded option value to where the replay keeps the
// files.
func withFixtureRoot(layout *fixtureLayout, value any) any {
	switch typed := value.(type) {
	case string:
		if moved := layout.mapOriginal(typed); moved != tspath.NormalizeSlashes(typed) {
			return moved
		}
		return typed
	case []any:
		for index, item := range typed {
			typed[index] = withFixtureRoot(layout, item)
		}
	}
	return value
}

// recordedPaths reads the `paths` option with its patterns in the order the config lists them, which is the order
// typescript-go keeps them in.
func recordedPaths(layout *fixtureLayout, raw json.RawMessage) (*collections.OrderedMap[string, any], bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('{') {
		return nil, false
	}
	paths := &collections.OrderedMap[string, any]{}
	for decoder.More() {
		pattern, err := decoder.Token()
		var targets []any
		if err != nil || decoder.Decode(&targets) != nil {
			return nil, false
		}
		paths.Set(pattern.(string), withFixtureRoot(layout, targets))
	}
	return paths, true
}

// parseRecordedOption sets a compiler option the exporter recorded from program.getCompilerOptions(), in the form
// typescript-go reads a parsed config's options in: enum members as their numbers. It reports whether typescript-go
// has the option.
func parseRecordedOption(layout *fixtureLayout, options *core.CompilerOptions, key string, raw json.RawMessage) bool {
	if key != configFilePathOption && key != pathsBasePathOption && tsoptions.CommandLineCompilerOptionsMap.Get(key) == nil {
		return false
	}
	if key == pathsOption {
		paths, ok := recordedPaths(layout, raw)
		if ok {
			tsoptions.ParseCompilerOptions(key, paths, options)
		}
		return ok
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	tsoptions.ParseCompilerOptions(key, withFixtureRoot(layout, value), options)
	return true
}
