package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Output of test runs and output passed on from another process.
const (
	testSetupReason   = "A test runner loads this set-up file before the tests, so its output is read in test runs."
	testSuiteReason   = "This file declares tests with a test runner and exports nothing, so its output is read in test runs."
	childOutputReason = "This call only passes on what a child process wrote, so the text is that program's output and not a log message of this one."
)

var (
	testSetupFile    = jsre.MustCompile(`(?:^|/)(?:vitest|jest)[.-](?:global[.-]?)?setup\.[cm]?[jt]sx?$|(?:^|/)setupTests\.[jt]sx?$`, "i")
	setupFileName    = regexp.MustCompile(`(?:^|[._-])(?i:setup|tests?|spec|jest|vitest|mocks?)(?:[._-]|$)|^(?:setup|test|mock)[A-Z]|Setup|Tests?[A-Z.]|Mock`)
	configComment    = regexp.MustCompile(`(?m)^\s*/\*[\s\S]*?\*/|(?:^|\s)//.*$`)
	globalTestSetups = regexp.MustCompile(`\bglobalSetup["']?\s*:\s*(\[[^\]]*\]|["'][^"'\n]*["'])`)
	testConfigSetups = regexp.MustCompile(`\b(?:setupFiles|setupFilesAfterEnv)["']?\s*:\s*(\[[^\]]*\]|["'][^"'\n]*["'])`)
	quotedPath       = regexp.MustCompile(`["']([^"'\n]+)["']`)
	testConfigName   = regexp.MustCompile(`^(?:vitest|vite|jest)(?:\.[\w-]+)*\.config\.[cm]?[jt]s$`)
	testConfigRuns   = regexp.MustCompile(`\binclude["']?\s*:\s*(\[[^\]]*\])`)
	testRunners      = jskit.NewSet("vitest", "@jest/globals", "node:test", "mocha")
	testDeclarations = jskit.NewSet("describe", "it", "test", "suite")
	chunkTexts       = jskit.NewSet("toString", "trim", "trimEnd", "trimStart")
)

// harnessReason is "" when neither the name of the file nor a test configuration puts it in a test harness.
func harnessReason(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string) string {
	if testSetupFile.Test(file) {
		return testSetupReason
	}
	fileName := tspath.NormalizeSlashes(sourceFile.FileName())
	root, found := frontendlifecycle.NearestPackageRoot(fileSystem, tspath.GetDirectoryPath(fileName))
	if !found {
		return ""
	}
	configs := testConfigTexts(fileSystem, root)
	// The set-up can also list a module of the application, such as polyfills.ts or migrate.ts, which prints in
	// production too.
	namedAsSetup := setupFileName.MatchString(tspath.GetBaseFileName(fileName))
	switch {
	case namedAsSetup && listsAsSetup(configs, globalTestSetups, root, fileName):
		return testSetupReason
	case namedAsSetup && !exportsSomething(sourceFile) && !strings.Contains(sourceFile.Text(), "module.exports") &&
		listsAsSetup(configs, testConfigSetups, root, fileName):
		return testSetupReason
	case declaresTests(sourceFile) && listsAsTest(configs, fileName):
		return testSuiteReason
	}
	return ""
}

// testConfigTexts are the runner configurations of a package, and package.json, which can hold the one of Jest.
func testConfigTexts(fileSystem vfs.FS, root string) []string {
	names := []string{"package.json"}
	for _, name := range fileSystem.GetAccessibleEntries(root).Files {
		if testConfigName.MatchString(name) {
			names = append(names, name)
		}
	}
	var texts []string
	for _, name := range names {
		if text, readable := fileSystem.ReadFile(tspath.CombinePaths(root, name)); readable {
			texts = append(texts, configComment.ReplaceAllString(text, ""))
		}
	}
	return texts
}

// quotedSettings are the quoted entries of the settings that a pattern finds in the configurations.
func quotedSettings(configs []string, setting *regexp.Regexp) []string {
	var entries []string
	for _, text := range configs {
		for _, found := range setting.FindAllStringSubmatch(text, -1) {
			for _, entry := range quotedPath.FindAllStringSubmatch(found[1], -1) {
				entries = append(entries, strings.TrimPrefix(entry[1], "<rootDir>/"))
			}
		}
	}
	return entries
}

func listsAsSetup(configs []string, setting *regexp.Regexp, root, fileName string) bool {
	return slices.ContainsFunc(quotedSettings(configs, setting), func(entry string) bool {
		path := tspath.ResolvePath(root, entry)
		return path == fileName || path == tspath.RemoveFileExtension(fileName)
	})
}

// listsAsTest is whether a pattern such as `checks/**/*.live.ts` names the ending of the file.
func listsAsTest(configs []string, fileName string) bool {
	return slices.ContainsFunc(quotedSettings(configs, testConfigRuns), func(entry string) bool {
		_, ending, isPattern := strings.Cut(tspath.GetBaseFileName(entry), "*")
		return isPattern && strings.HasPrefix(ending, ".") && strings.HasSuffix(fileName, ending)
	})
}

// declaresTests is a module without exports that calls `describe` or `it` from a test runner at its top level.
func declaresTests(sourceFile *ast.SourceFile) bool {
	if exportsSomething(sourceFile) {
		return false
	}
	importsRunner := slices.ContainsFunc(moduleBindings(sourceFile), func(binding moduleBinding) bool {
		return testRunners.Has(binding.module) && testDeclarations.Has(binding.original)
	})
	return importsRunner && slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		return ast.IsExpressionStatement(statement) && ast.IsCallExpression(statement.Expression()) &&
			testDeclarations.Has(calledName(statement.Expression()))
	})
}

// relaysChildOutput is a console call in a `child.stdout.on('data', …)` or `monitor.on('stderr', …)` listener that
// prints the chunk, perhaps behind a fixed label, when nothing else in the listener is given the chunk.
func relaysChildOutput(call *ast.Node) bool {
	listener := tsx.FindAncestor(call, ast.IsFunctionLike)
	if listener == nil || !listensToChildStream(listener) {
		return false
	}
	parameters := tsx.Parameters(listener)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return false
	}
	chunk := parameters[0].Name().Text()
	printed := false
	for _, argument := range tsx.Arguments(call) {
		fromChunk, plain := relayedText(argument, chunk)
		if !plain {
			return false
		}
		printed = printed || fromChunk
	}
	return printed && !handsChunkElsewhere(listener, chunk)
}

func listensToChildStream(listener *ast.Node) bool {
	registration := tsx.Parent(listener)
	if !ast.IsCallExpression(registration) {
		return false
	}
	callee := tsx.Unreparse(registration.Expression())
	arguments := tsx.Arguments(registration)
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "on" || len(arguments) != 2 ||
		arguments[1] != listener || !ast.IsStringLiteralLike(arguments[0]) {
		return false
	}
	if event := arguments[0].Text(); event == "stdout" || event == "stderr" {
		return true
	}
	stream := tsx.Unreparse(callee.Expression())
	return arguments[0].Text() == "data" && ast.IsPropertyAccessExpression(stream) &&
		(stream.Name().Text() == "stdout" || stream.Name().Text() == "stderr")
}

// relayedText reads one console argument: plain is false when it says more than a fixed label and the chunk.
func relayedText(argument *ast.Node, chunk string) (fromChunk, plain bool) {
	argument = unwrapParentheses(argument)
	switch {
	case ast.IsStringLiteralLike(argument):
		return false, true
	case isChunkText(argument, chunk):
		return true, true
	case ast.IsBinaryExpression(argument) && argument.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken:
		leftChunk, leftPlain := relayedText(argument.AsBinaryExpression().Left, chunk)
		rightChunk, rightPlain := relayedText(argument.AsBinaryExpression().Right, chunk)
		return leftChunk || rightChunk, leftPlain && rightPlain
	case ast.IsTemplateExpression(argument):
		spans := argument.AsTemplateExpression().TemplateSpans.Nodes
		onlyChunk := !slices.ContainsFunc(spans, func(span *ast.Node) bool { return !isChunkText(span.Expression(), chunk) })
		return onlyChunk, onlyChunk
	}
	return false, false
}

// isChunkText is the chunk itself, `chunk.toString().trim()` or `String(chunk)`.
func isChunkText(expression *ast.Node, chunk string) bool {
	if ast.IsIdentifier(expression) {
		return expression.Text() == chunk
	}
	if !ast.IsCallExpression(expression) {
		return false
	}
	callee := tsx.Unreparse(expression.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return chunkTexts.Has(callee.Name().Text()) && isChunkText(tsx.Unreparse(callee.Expression()), chunk)
	}
	arguments := tsx.Arguments(expression)
	return ast.IsIdentifier(callee) && callee.Text() == "String" && len(arguments) == 1 && isChunkText(arguments[0], chunk)
}

// handsChunkElsewhere is true when a logger or a parser also gets the chunk or it is collected, as in
// `output += chunk`, so the console call may repeat it.
func handsChunkElsewhere(listener *ast.Node, chunk string) bool {
	// A search of an argument or stored value covers all nested uses, including other calls.
	values := map[*ast.Node]bool{}
	return maintanalysis.SearchNodes(listener, func(node *ast.Node) model.WalkStep {
		if values[node] {
			if mentionsChunk(node, chunk) {
				return model.WalkStepStop
			}
			return model.WalkStepSkipChildren
		}
		switch {
		case ast.IsVariableDeclaration(node) && node.Initializer() != nil:
			values[tsx.Unreparse(node.Initializer())] = true
		case ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind):
			values[tsx.Unreparse(node.AsBinaryExpression().Right)] = true
		case ast.IsCallExpression(node):
			callee := tsx.Unreparse(node.Expression())
			if ast.IsIdentifier(callee) && callee.Text() == "String" || ast.IsPropertyAccessExpression(callee) &&
				ast.IsIdentifier(callee.Expression()) && callee.Expression().Text() == "console" {
				return model.WalkStepContinue
			}
			for _, argument := range tsx.Arguments(node) {
				values[tsx.Unreparse(argument)] = true
			}
		}
		return model.WalkStepContinue
	})
}

func mentionsChunk(node *ast.Node, chunk string) bool {
	return maintanalysis.SearchNodes(node, func(part *ast.Node) model.WalkStep {
		if ast.IsIdentifier(part) && part.Text() == chunk {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}
