package quality

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	typeSafetyHygieneTypescriptFile = jsre.MustCompile(`\.[cm]?tsx?$`, "i")
	e2eTestDirectory                = jsre.MustCompile(`(?:^|[/\\])e2e-test[/\\]`, "i")
	benchmarkFile                   = jsre.MustCompile(`\.bench\.[cm]?[jt]sx?$`, "i")
	// The compiler accepts two or three contiguous slashes in a line comment, not a directive nested in commented-out code.
	lineSuppressionDirective = jsre.MustCompile(`^\/\/\/?\s*@ts-(ignore|expect-error|nocheck)\b(.*)$`, "s")
	// The last line of a block comment can put a `*` gutter before the directive.
	blockSuppressionDirective = jsre.MustCompile(`^\s*(?:[/*]+\s*)?@ts-(ignore|expect-error|nocheck)\b(.*)$`, "s")
	invalidTestCaseReason     = jsre.MustCompile(`^\s*\/\/\s*invalid:(.*)$`, "i")
	expectedFailureWords      = jsre.MustCompile(`\b(?:errors?|fails?|rejects?)\b`, "i")
	actWarning                = jsre.MustCompile(`\bact\s*\([^)]*\).*\bwarnings?\b`, "i")
	invalidInputWords         = jsre.MustCompile(`\b(?:unknown|wrong|unexpected|invalid|extra|missing|unsupported) (?:props?|property|properties|fields?|keys?|generics?|arguments?)\b`, "i")
	wordCharacter             = jsre.MustCompile(`[\p{L}\p{N}]`, "u")
	watchedDirective          = jsre.MustCompile(`@ts-(?:ignore|expect-error|nocheck)`, "")
	canonicalInteger          = jsre.MustCompile(`^(?:0|[1-9]\d*)$`, "")
	focusedTestHint           = jsre.MustCompile(`\bonly\b|\bf(?:it|describe)\b`, "")
	vitestOrMochaImport       = jsre.MustCompile(`(["'`+"`"+`])(?:vitest|mocha)\1`, "")
	doubleAssertionOpening    = jsre.MustCompile(`\bas\b|<`, "")
	doubleAssertionTypeName   = jsre.MustCompile(`\b(?:unknown|any)\b`, "")
	blockCommentEnd           = jsre.MustCompile(`\*\/\s*$`, "")
)

// ECMAScript array indices end at 2**32 - 2, because an array's length must itself fit in 32 bits.
const maxArrayIndex = 4294967294

var (
	focusableRunners = map[string]bool{"describe": true, "it": true, "test": true, "suite": true}
	// Jasmine's focused forms, which are plain functions rather than `.only` members.
	jasmineFocused = map[string]bool{"fit": true, "fdescribe": true}
	// Vitest chain flags that a test's registration options still apply over.
	vitestChainModifiers = map[string]bool{"concurrent": true, "sequential": true}
	// `test.concurrent.only(...)` and `test.describe.serial.only(...)` still focus the runner.
	runnerModifiers = map[string]bool{"concurrent": true, "sequential": true, "serial": true, "parallel": true, "describe": true}
)

// VitestRunnerIdentity names a vitest registration function.
type VitestRunnerIdentity string

const (
	VitestRunnerIdentityTest  VitestRunnerIdentity = "vitest:test"
	VitestRunnerIdentitySuite VitestRunnerIdentity = "vitest:suite"
)

// optionRunnerKind is the OptionRunnerKind union; "" is undefined.
type optionRunnerKind string

const (
	optionRunnerNodeTest  optionRunnerKind = "node-test"
	optionRunnerNodeSuite optionRunnerKind = "node-suite"
	optionRunnerVitest    optionRunnerKind = "vitest"
)

// testRunnerScan holds the two per-file WeakMaps of the TS (referencedDeclarations, reassignedContexts) together with the
// checker of the file; it lives for one entry call, which sees one file.
type testRunnerScan struct {
	typeChecker        func() *checker.Checker
	referenced         map[*ast.Node]bool
	reassignedContexts map[*ast.Node]bool
	adapters           map[string]runnerAdapter
}

func newTestRunnerScan(typeChecker func() *checker.Checker) *testRunnerScan {
	return &testRunnerScan{typeChecker: typeChecker, reassignedContexts: map[*ast.Node]bool{}}
}

// A runner imported under another name (`import { test as nodeTest } from 'node:test'`) is still a runner.
func runnerNamesOf(sourceFile *ast.SourceFile) map[string]bool {
	runnerNames := map[string]bool{}
	for name := range focusableRunners {
		runnerNames[name] = true
	}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		importDeclaration := statement.AsImportDeclaration()
		importClause, moduleSpecifier := importDeclaration.ImportClause, importDeclaration.ModuleSpecifier
		if importClause == nil || importClause.IsTypeOnly() {
			continue
		}
		importsNodeTest := ast.IsStringLiteral(moduleSpecifier) && moduleSpecifier.Text() == "node:test"
		if importsNodeTest && importClause.Name() != nil {
			runnerNames[importClause.Name().Text()] = true
		}
		bindings := importClause.AsImportClause().NamedBindings
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		for _, specifier := range bindings.Elements() {
			if specifier.IsTypeOnly() || !focusableRunners[specifier.PropertyNameOrName().Text()] {
				continue
			}
			runnerNames[specifier.Name().Text()] = true
		}
	}
	return runnerNames
}

func isTestExpressionWrapper(node *ast.Node) bool {
	return ast.IsParenthesizedExpression(node) ||
		ast.IsAsExpression(node) ||
		ast.IsTypeAssertion(node) ||
		ast.IsNonNullExpression(node) ||
		ast.IsSatisfiesExpression(node)
}

// unwrapTestExpression accepts nil, as the TS overload for `Node | undefined` does.
func unwrapTestExpression(node *ast.Node) *ast.Node {
	for node != nil && isTestExpressionWrapper(node) {
		node = node.Expression()
	}
	return node
}

func outerTestExpression(node *ast.Node) *ast.Node {
	for node.Parent != nil && isTestExpressionWrapper(node.Parent) && node.Parent.Expression() == node {
		node = node.Parent
	}
	return node
}

func isMemberAccess(node *ast.Node) bool {
	return ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)
}

func refersToImport(scan *testRunnerScan, identifier *ast.Node) bool {
	declaration := astkit.FirstDeclaration(identifier, scan.typeChecker())
	return declaration != nil && (ast.IsImportClause(declaration) || ast.IsImportSpecifier(declaration))
}

func isFocusableRunner(scan *testRunnerScan, expression *ast.Node, runnerNames map[string]bool) bool {
	node := unwrapTestExpression(expression)
	if ast.IsIdentifier(node) {
		// An imported alias is an ordinary name wherever a parameter or local shadows the import.
		return (runnerNames[node.Text()] && (focusableRunners[node.Text()] || refersToImport(scan, node))) ||
			isExplicitFocusRunner(scan, node)
	}
	if ast.IsCallExpression(node) {
		// `it.each(cases).only(...)`
		callee := unwrapTestExpression(node.Expression())
		member, _ := focusedMemberName(callee)
		return isMemberAccess(callee) &&
			member == "each" &&
			isFocusableRunner(scan, callee.Expression(), runnerNames)
	}
	if !isMemberAccess(node) {
		return false
	}
	member, _ := focusedMemberName(node)
	return isExplicitFocusRunner(scan, node) ||
		(runnerModifiers[member] && isFocusableRunner(scan, node.Expression(), runnerNames))
}

func isExplicitFocusRunner(scan *testRunnerScan, node *ast.Node) bool {
	// Only a binding from vitest or mocha can be `bench` or `context`, so a file that never names either module is
	// settled without building a type checker.
	member, _ := focusedMemberName(node)
	if !ast.IsIdentifier(node) && member != "bench" && member != "context" {
		return false
	}
	if !vitestOrMochaImport.Test(ast.GetSourceFileOfNode(node).Text()) {
		return false
	}
	typeChecker := scan.typeChecker()
	if ast.IsIdentifier(node) {
		declaration := astkit.FirstDeclaration(node, typeChecker)
		var imported *runnerImport
		if declaration != nil {
			imported = optionRunnerImport(declaration, typeChecker)
		}
		return imported != nil &&
			((imported.moduleName == "vitest" && imported.exportName == "bench") ||
				(imported.moduleName == "mocha" && imported.exportName == "context"))
	}
	module, _ := namespaceRunnerModule(node.Expression(), typeChecker)
	if member == "bench" {
		return module == "vitest"
	}
	return member == "context" && module == "mocha"
}

// focusedMemberName returns ok false where the TS returns undefined.
func focusedMemberName(node *ast.Node) (name string, ok bool) {
	if ast.IsPropertyAccessExpression(node) {
		return node.Name().Text(), true
	}
	if !ast.IsElementAccessExpression(node) {
		return "", false
	}
	key := unwrapTestExpression(node.AsElementAccessExpression().ArgumentExpression)
	if key != nil && ast.IsStringLiteralLike(key) {
		return key.Text(), true
	}
	return "", false
}

func isInvokedExpression(node *ast.Node) bool {
	parent := node.Parent
	if ast.IsCallExpression(parent) {
		return parent.Expression() == node
	}
	return ast.IsTaggedTemplateExpression(parent) && parent.AsTaggedTemplateExpression().Tag == node
}

func referencedSymbol(typeChecker *checker.Checker, identifier *ast.Node) *ast.Symbol {
	parent := identifier.Parent
	if ast.IsShorthandPropertyAssignment(parent) {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	if ast.IsExportSpecifier(parent) {
		return typeChecker.GetExportSpecifierLocalTargetSymbol(parent)
	}
	return typeChecker.GetSymbolAtLocation(identifier)
}

// Collected once per file: searching the file again for every stored factory is quadratic.
func referencedDeclarationsOf(scan *testRunnerScan, sourceFile *ast.SourceFile) map[*ast.Node]bool {
	if scan.referenced != nil {
		return scan.referenced
	}
	typeChecker := scan.typeChecker()
	referenced := map[*ast.Node]bool{}
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !ast.IsIdentifier(node) {
			return
		}
		symbol := referencedSymbol(typeChecker, node)
		if symbol == nil || symbol.ValueDeclaration == nil {
			return
		}
		// The declaration's own name is not a use of it.
		if ast.GetNameOfDeclaration(symbol.ValueDeclaration) != node {
			referenced[symbol.ValueDeclaration] = true
		}
	})
	scan.referenced = referenced
	return referenced
}

// Only a factory that provably never runs stays quiet; any other use may call it and register focused tests.
func isDeadFactory(scan *testRunnerScan, factory *ast.Node) bool {
	parent := factory.Parent
	if ast.IsExpressionStatement(parent) || ast.IsVoidExpression(parent) {
		return true
	}
	if !ast.IsVariableDeclaration(parent) || !ast.IsIdentifier(parent.Name()) {
		return false
	}
	if parent.Parent.LoadFlags()&ast.NodeFlagsConst == 0 {
		return false
	}
	if ast.GetCombinedModifierFlags(parent)&ast.ModifierFlagsExport != 0 {
		return false
	}
	return !referencedDeclarationsOf(scan, ast.GetSourceFileOfNode(parent))[parent]
}

type runnerAdapter struct {
	onlyReferences int
	skipRunner     string
	escaped        bool
}

// A helper can expose both runner modifiers without registering a test.
// Require direct, top-level forwarding and keep the warning if the file
// reads helper.only anywhere else, even to pass it to another function.
func delegatedModifier(target *ast.Node, modifier string) *ast.Node {
	assignment := target.Parent
	if !ast.IsAssignmentExpression(assignment, true) || assignment.AsBinaryExpression().Left != target ||
		!ast.IsExpressionStatement(assignment.Parent) || !ast.IsSourceFile(assignment.Parent.Parent) {
		return nil
	}
	arrow := assignment.AsBinaryExpression().Right
	if !ast.IsArrowFunction(arrow) || len(tsx.Parameters(arrow)) == 0 || !ast.IsCallExpression(arrow.Body()) {
		return nil
	}
	callee := arrow.Body().Expression()
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != modifier || !ast.IsIdentifier(callee.Expression()) {
		return nil
	}
	return callee
}

// A local alias, destructuring or callback can invoke .only indirectly.
// Allow the final CommonJS export, but not a local object with the same shape.
func adapterEscapes(identifier *ast.Node) bool {
	parent := identifier.Parent
	if ast.IsShorthandPropertyAssignment(parent) {
		object := parent.Parent
		assignment := object.Parent
		if !ast.IsAssignmentExpression(assignment, true) || assignment.AsBinaryExpression().Right != object ||
			!ast.IsModuleExportsAccessExpression(assignment.AsBinaryExpression().Left) {
			return true
		}
		statement := assignment.Parent
		if !ast.IsExpressionStatement(statement) || !ast.IsSourceFile(statement.Parent) {
			return true
		}
		statements := tsx.Statements(statement.Parent)
		return statements[len(statements)-1] != statement
	}
	return !ast.IsDeclarationName(identifier) && !ast.IsExportSpecifier(parent) && !ast.IsPropertyAccessExpression(parent)
}

func runnerAdapters(source *ast.SourceFile) map[string]runnerAdapter {
	adapters := map[string]runnerAdapter{}
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if !ast.IsIdentifier(node) {
			return
		}
		name := node.Text()
		adapter := adapters[name]
		parent := node.Parent
		member, known := focusedMemberName(parent)
		if !known || parent.Expression() != node {
			if !adapterEscapes(node) {
				return
			}
			adapter.escaped = true
		} else if member == "only" {
			adapter.onlyReferences++
		} else if member == "skip" {
			if callee := delegatedModifier(parent, member); callee != nil {
				adapter.skipRunner = callee.Expression().Text()
			}
		} else {
			return
		}
		adapters[name] = adapter
	})
	return adapters
}

func isFocusDelegate(scan *testRunnerScan, node *ast.Node) bool {
	arrow := node.Parent.Parent
	if !ast.IsArrowFunction(arrow) || !ast.IsAssignmentExpression(arrow.Parent, true) {
		return false
	}
	target := arrow.Parent.AsBinaryExpression().Left
	if !ast.IsPropertyAccessExpression(target) || target.Name().Text() != "only" ||
		!ast.IsIdentifier(target.Expression()) || delegatedModifier(target, "only") != node {
		return false
	}
	if scan.adapters == nil {
		scan.adapters = runnerAdapters(ast.GetSourceFileOfNode(node))
	}
	adapter := scan.adapters[target.Expression().Text()]
	return !adapter.escaped && adapter.onlyReferences == 1 && adapter.skipRunner == node.Expression().Text()
}

// definesFocusedVariant: `check.only = (title) => { it.only(title, run) }` offers a focused variant of a helper. It
// focuses nothing while the variant is never used.
func definesFocusedVariant(node *ast.Node) bool {
	for function := node.Parent; function != nil; function = function.Parent {
		if !ast.IsFunctionLike(function) || !ast.IsAssignmentExpression(function.Parent, true) {
			continue
		}
		target := function.Parent.AsBinaryExpression().Left
		if name, _ := focusedMemberName(target); name != "only" || !ast.IsIdentifier(target.Expression()) {
			continue
		}
		return onlyCalledInFile(target)
	}
	return false
}

// onlyCalledInFile is whether the file declares the receiver of the member and otherwise just calls it, so that no other
// place can reach the member.
func onlyCalledInFile(member *ast.Node) bool {
	declared := false
	escapes := maintanalysis.SearchNodes(ast.GetSourceFileOfNode(member).AsNode(), func(node *ast.Node) model.WalkStep {
		if !ast.IsIdentifier(node) || node.Text() != member.Expression().Text() || node.Parent == member {
			return model.WalkStepContinue
		}
		if (ast.IsVariableDeclaration(node.Parent) || ast.IsFunctionDeclaration(node.Parent)) && node.Parent.Name() == node {
			declared = true
			if ast.GetCombinedModifierFlags(node.Parent)&ast.ModifierFlagsExport != 0 {
				return model.WalkStepStop
			}
		} else if !ast.IsCallExpression(node.Parent) || node.Parent.Expression() != node {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
	return declared && !escapes
}

func isFocusedMember(scan *testRunnerScan, node *ast.Node, runnerNames map[string]bool) bool {
	if !isMemberAccess(node) {
		return false
	}
	if member, _ := focusedMemberName(node); member != "only" || !isFocusableRunner(scan, node.Expression(), runnerNames) {
		return false
	}
	// `it.only(...)` and `describe.only.each(table)(...)` run focused; a bare `it.only` or `it.only.each` reference does not.
	expression := outerTestExpression(node)
	parent := expression.Parent
	if parentMember, _ := focusedMemberName(parent); isMemberAccess(parent) && parent.Expression() == expression && parentMember == "each" {
		// `.each(table)` only builds a function; tests are registered when that function is called.
		each := outerTestExpression(parent)
		if !isInvokedExpression(each) {
			return false
		}
		factory := outerTestExpression(each.Parent)
		// A factory invoked on the spot shows its registration options; a stored or passed one does not.
		return !isDeadFactory(scan, factory) && !(isInvokedExpression(factory) && isVitestTestUnfocused(scan, node, factory.Parent))
	}
	return isInvokedExpression(expression) && !isVitestTestUnfocused(scan, node, expression.Parent) && !isFocusDelegate(scan, node) && !definesFocusedVariant(node)
}

func isJasmineFocusedCall(node *ast.Node) bool {
	if !ast.IsCallExpression(node) || !ast.IsIdentifier(node.Expression()) {
		return false
	}
	if !jasmineFocused[node.Expression().Text()] {
		return false
	}
	// `fit` is also a common name outside test runners, so a title string must lead the arguments.
	arguments := tsx.Arguments(node)
	return len(arguments) > 0 && ast.IsStringLiteralLike(arguments[0]) && !callsOwnFunction(node)
}

func isPrimitiveLiteral(node *ast.Node) bool {
	return ast.IsStringLiteralLike(node) ||
		ast.IsNumericLiteral(node) ||
		ast.IsBigIntLiteral(node) ||
		node.Kind == ast.KindNullKeyword ||
		node.Kind == ast.KindTrueKeyword ||
		node.Kind == ast.KindFalseKeyword
}

// readOnlyOption returns defined false where the TS returns undefined.
func readOnlyOption(properties []*ast.Node) (value bool, defined bool) {
	// A later spread or computed property can overwrite an earlier literal value.
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if ast.IsSpreadAssignment(property) {
			spread := unwrapTestExpression(property.Expression())
			if isPrimitiveLiteral(spread) {
				continue
			}
			if !ast.IsObjectLiteralExpression(spread) {
				return false, true
			}
			if copied, copiedDefined := readCopiedOnlyOption(spread.Properties()); copiedDefined {
				return copied, true
			}
			continue
		}
		key := property.Name()
		if ast.IsComputedPropertyName(property.Name()) {
			key = unwrapTestExpression(property.Name().Expression())
		}
		if ast.IsComputedPropertyName(property.Name()) && !ast.IsStringLiteralLike(key) && !ast.IsNumericLiteral(key) {
			return false, true
		}
		if (ast.IsIdentifier(key) || ast.IsStringLiteralLike(key)) && key.Text() == "only" {
			return ast.IsPropertyAssignment(property) &&
				unwrapTestExpression(property.Initializer()).Kind == ast.KindTrueKeyword, true
		}
	}
	return false, false
}

// staticPropertyKey returns ok false where the TS returns undefined.
func staticPropertyKey(property *ast.Node) (key string, ok bool) {
	name := property.Name()
	if name == nil {
		return "", false
	}
	if ast.IsComputedPropertyName(name) {
		expression := unwrapTestExpression(name.Expression())
		if ast.IsStringLiteralLike(expression) || ast.IsNumericLiteral(expression) {
			return expression.Text(), true
		}
		return "", false
	}
	if ast.IsIdentifier(name) || ast.IsStringLiteral(name) || ast.IsNumericLiteral(name) {
		return name.Text(), true
	}
	return "", false
}

func mayDefineKey(property *ast.Node, key string) bool {
	if ast.IsSpreadAssignment(property) {
		spread := unwrapTestExpression(property.Expression())
		if ast.IsObjectLiteralExpression(spread) {
			return slices.ContainsFunc(spread.Properties(), func(inner *ast.Node) bool { return mayDefineKey(inner, key) })
		}
		return !isPrimitiveLiteral(spread)
	}
	definedKey, defined := staticPropertyKey(property)
	return !defined || definedKey == key
}

func isArrayIndex(key string) bool {
	if !canonicalInteger.Test(key) {
		return false
	}
	number, err := strconv.ParseFloat(key, 64)
	return err == nil && number <= maxArrayIndex
}

// Array index keys are enumerated first and a redefined key keeps its first position, whatever the source order shows.
func mayBeEnumeratedEarly(accessor *ast.Node, earlier []*ast.Node) bool {
	key, defined := staticPropertyKey(accessor)
	return !defined || isArrayIndex(key) || slices.ContainsFunc(earlier, func(property *ast.Node) bool { return mayDefineKey(property, key) })
}

// Copying runs getters in key order, so one can change an `only` that has not been copied yet.
func readOnlyOptionDuringCopy(properties []*ast.Node, canChangeOnly func(property *ast.Node) bool) (value bool, defined bool) {
	value, defined = readOnlyOption(properties)
	firstIndex := slices.IndexFunc(properties, canChangeOnly)
	if !value || firstIndex < 0 {
		return value, defined
	}
	if _, laterDefined := readOnlyOption(properties[firstIndex:]); laterDefined {
		return false, true
	}
	for index, property := range properties {
		if canChangeOnly(property) && mayBeEnumeratedEarly(property, properties[:index]) {
			return false, true
		}
	}
	return true, true
}

func readCopiedOnlyOption(properties []*ast.Node) (value bool, defined bool) {
	return readOnlyOptionDuringCopy(properties, ast.IsAccessor)
}

func canReachOwnObject(getter *ast.Node) bool {
	if !ast.IsGetAccessorDeclaration(getter) {
		return false
	}
	reachesObject := false
	maintanalysis.WalkNodes(getter, func(node *ast.Node) {
		reachesObject = reachesObject || node.Kind == ast.KindThisKeyword || node.Kind == ast.KindSuperKeyword
	})
	return reachesObject
}

// Inline options have no other reference, so their getters can only change `only` through `this` or `super`.
func readDirectOnlyOption(properties []*ast.Node) (value bool, defined bool) {
	return readOnlyOptionDuringCopy(properties, canReachOwnObject)
}

// Only a literal `only: false` that nothing later can overwrite counts.
func setsOnlyFalse(options *ast.Node) bool {
	properties := options.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if property.Name() == nil || !ast.IsIdentifier(property.Name()) {
			return false
		}
		if property.Name().Text() != "only" {
			continue
		}
		return ast.IsPropertyAssignment(property) && property.Initializer().Kind == ast.KindFalseKeyword
	}
	return false
}

// Vitest merges a test's options over its chain flags, so `test.only(name, { only: false }, fn)` is not focused.
// Suites and node:test keep the `.only` modifier whatever the options say.
func isVitestTestUnfocused(scan *testRunnerScan, member *ast.Node, registration *ast.Node) bool {
	receiver := unwrapTestExpression(member.Expression())
	for isMemberAccess(receiver) {
		name, _ := focusedMemberName(receiver)
		if !vitestChainModifiers[name] {
			break
		}
		receiver = unwrapTestExpression(receiver.Expression())
	}
	if !ast.IsIdentifier(receiver) || !ast.IsCallExpression(registration) {
		return false
	}
	arguments := tsx.Arguments(registration)
	if len(arguments) < 2 {
		return false
	}
	options := unwrapTestExpression(arguments[1])
	if options == nil || !ast.IsObjectLiteralExpression(options) || !setsOnlyFalse(options) {
		return false
	}
	typeChecker := scan.typeChecker()
	declaration := astkit.FirstDeclaration(receiver, typeChecker)
	var imported *runnerImport
	if declaration != nil {
		imported = optionRunnerImport(declaration, typeChecker)
	}
	return imported != nil && imported.moduleName == "vitest" && (imported.exportName == "test" || imported.exportName == "it")
}

// RequiredRunnerModuleCall returns the module name of a require call; ok is false when undefined.
func RequiredRunnerModuleCall(node *ast.Node, typeChecker *checker.Checker) (moduleName string, ok bool) {
	initializer := unwrapTestExpression(node)
	if initializer == nil || !ast.IsCallExpression(initializer) || len(tsx.Arguments(initializer)) != 1 {
		return "", false
	}
	expression, module := initializer.Expression(), tsx.Arguments(initializer)[0]
	if ast.IsIdentifier(expression) &&
		expression.Text() == "require" &&
		astkit.FirstDeclaration(expression, typeChecker) == nil &&
		ast.IsStringLiteralLike(module) {
		return module.Text(), true
	}
	return "", false
}

func requiredRunnerModule(declaration *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if !ast.IsVariableDeclarationList(declaration.Parent) || declaration.Parent.LoadFlags()&ast.NodeFlagsConst == 0 {
		return "", false
	}
	return RequiredRunnerModuleCall(declaration.Initializer(), typeChecker)
}

func writesTestContext(identifier *ast.Node) bool {
	reference := outerTestExpression(identifier)
	if ast.IsAssignmentTarget(reference) {
		return true
	}
	parent := reference.Parent
	if !isMemberAccess(parent) || parent.Expression() != reference {
		return false
	}
	// A computed key that cannot be read may name `test`.
	member, named := focusedMemberName(parent)
	if !named {
		member = "test"
	}
	return member == "test" && ast.IsAssignmentTarget(outerTestExpression(parent))
}

func contextIsReassigned(scan *testRunnerScan, parameter *ast.Node, callback *ast.Node, typeChecker *checker.Checker) bool {
	if cached, known := scan.reassignedContexts[parameter]; known {
		return cached
	}
	reassigned := false
	maintanalysis.WalkNodes(callback, func(node *ast.Node) {
		if reassigned || !ast.IsIdentifier(node) || !writesTestContext(node) {
			return
		}
		var reference *ast.Symbol
		if ast.IsShorthandPropertyAssignment(node.Parent) {
			reference = typeChecker.GetShorthandAssignmentValueSymbol(node.Parent)
		} else {
			reference = typeChecker.GetSymbolAtLocation(node)
		}
		reassigned = reference != nil && reference.ValueDeclaration == parameter
	})
	scan.reassignedContexts[parameter] = reassigned
	return reassigned
}

// nodeContextRegistration is nil where the TS returns undefined.
func nodeContextRegistration(scan *testRunnerScan, receiver *ast.Node, typeChecker *checker.Checker) *ast.Node {
	identifier := unwrapTestExpression(receiver)
	if !ast.IsIdentifier(identifier) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsParameterDeclaration(symbol.ValueDeclaration) {
		return nil
	}
	parameter := symbol.ValueDeclaration
	callback := parameter.Parent
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return nil
	}
	if parameters := tsx.Parameters(callback); len(parameters) == 0 || parameters[0] != parameter {
		return nil
	}
	argument := outerTestExpression(callback)
	parentCall := argument.Parent
	if !ast.IsCallExpression(parentCall) {
		return nil
	}
	arguments := tsx.Arguments(parentCall)
	if len(arguments) > 3 || len(arguments) == 0 || arguments[len(arguments)-1] != argument {
		return nil
	}
	// A write in the callback may run before this call, including through a closure or a loop.
	if contextIsReassigned(scan, parameter, callback, typeChecker) {
		return nil
	}
	parentRunner := unwrapTestExpression(parentCall.Expression())
	if parentMember, _ := focusedMemberName(parentRunner); isMemberAccess(parentRunner) && parentMember == "only" {
		return parentRunner.Expression()
	}
	return parentRunner
}

func optionRunnerExport(moduleName string, exportName string) optionRunnerKind {
	if moduleName == "node:test" {
		if exportName == "test" || exportName == "it" || exportName == "default" {
			return optionRunnerNodeTest
		}
		if exportName == "describe" || exportName == "suite" {
			return optionRunnerNodeSuite
		}
	}
	if moduleName == "vitest" && focusableRunners[exportName] {
		return optionRunnerVitest
	}
	return ""
}

// namespaceRunnerModule returns ok false where the TS returns undefined.
func namespaceRunnerModule(receiver *ast.Node, typeChecker *checker.Checker) (string, bool) {
	identifier := unwrapTestExpression(receiver)
	if !ast.IsIdentifier(identifier) {
		return "", false
	}
	declaration := astkit.FirstDeclaration(identifier, typeChecker)
	if declaration == nil {
		return "", false
	}
	if ast.IsVariableDeclaration(declaration) {
		return requiredRunnerModule(declaration, typeChecker)
	}
	if !ast.IsNamespaceImport(declaration) || declaration.Parent.IsTypeOnly() {
		return "", false
	}
	module := declaration.Parent.Parent.AsImportDeclaration().ModuleSpecifier
	if ast.IsStringLiteral(module) {
		return module.Text(), true
	}
	return "", false
}

func optionRunnerKindOf(scan *testRunnerScan, expression *ast.Node, typeChecker *checker.Checker) optionRunnerKind {
	callee := unwrapTestExpression(expression)
	if isMemberAccess(callee) {
		member, named := focusedMemberName(callee)
		if !named || member == "" {
			return ""
		}
		if member == "concurrent" || member == "sequential" {
			if optionRunnerKindOf(scan, callee.Expression(), typeChecker) == optionRunnerVitest {
				return optionRunnerVitest
			}
			return ""
		}
		module, hasModule := namespaceRunnerModule(callee.Expression(), typeChecker)
		if hasModule && module != "" {
			if namespaceRunner := optionRunnerExport(module, member); namespaceRunner != "" {
				return namespaceRunner
			}
		}
		if member != "test" {
			return ""
		}
		runner := nodeContextRegistration(scan, callee.Expression(), typeChecker)
		if runner != nil && optionRunnerKindOf(scan, runner, typeChecker) == optionRunnerNodeTest {
			return optionRunnerNodeTest
		}
		return ""
	}
	if !ast.IsIdentifier(callee) {
		return ""
	}
	declaration := astkit.FirstDeclaration(callee, typeChecker)
	if declaration == nil {
		return ""
	}
	if ast.IsVariableDeclaration(declaration) {
		if module, ok := requiredRunnerModule(declaration, typeChecker); ok && module == "node:test" {
			return optionRunnerNodeTest
		}
	}
	if imported := optionRunnerImport(declaration, typeChecker); imported != nil {
		return optionRunnerExport(imported.moduleName, imported.exportName)
	}
	return ""
}

type runnerImport struct{ moduleName, exportName string }

// optionRunnerImport is nil where the TS returns undefined.
func optionRunnerImport(declaration *ast.Node, typeChecker *checker.Checker) *runnerImport {
	if ast.IsBindingElement(declaration) && ast.IsVariableDeclaration(declaration.Parent.Parent) {
		moduleName, found := requiredRunnerModule(declaration.Parent.Parent, typeChecker)
		element := declaration.AsBindingElement()
		if declaration.Initializer() == nil && element.DotDotDotToken == nil && found && moduleName != "" {
			name := declaration.PropertyNameOrName()
			if ast.IsIdentifier(name) || ast.IsStringLiteral(name) {
				return &runnerImport{moduleName: moduleName, exportName: name.Text()}
			}
		}
	} else if ast.IsImportSpecifier(declaration) || ast.IsImportClause(declaration) {
		importClause := declaration
		if ast.IsImportSpecifier(declaration) {
			importClause = declaration.Parent.Parent
		}
		if importClause.IsTypeOnly() || (ast.IsImportSpecifier(declaration) && declaration.IsTypeOnly()) {
			return nil
		}
		module := importClause.Parent.AsImportDeclaration().ModuleSpecifier
		if !ast.IsStringLiteral(module) {
			return nil
		}
		exportName := "default"
		if ast.IsImportSpecifier(declaration) {
			exportName = declaration.PropertyNameOrName().Text()
		}
		return &runnerImport{moduleName: module.Text(), exportName: exportName}
	}
	return nil
}

// NodeTestImportIdentity returns "node-test" or "node-suite"; "" when undefined.
func NodeTestImportIdentity(binding *ast.Symbol, typeChecker *checker.Checker) string {
	var declaration *ast.Node
	if len(binding.Declarations) > 0 {
		declaration = binding.Declarations[0]
	}
	if declaration != nil && (ast.IsVariableDeclaration(declaration) || ast.IsNamespaceImport(declaration)) {
		name := ast.GetNameOfDeclaration(declaration)
		if name != nil {
			if module, ok := namespaceRunnerModule(name, typeChecker); ok && module == "node:test" {
				return string(optionRunnerNodeTest)
			}
		}
	}
	if declaration == nil {
		return ""
	}
	imported := optionRunnerImport(declaration, typeChecker)
	if imported == nil || imported.moduleName != "node:test" {
		return ""
	}
	kind := optionRunnerExport(imported.moduleName, imported.exportName)
	if kind == optionRunnerNodeTest || kind == optionRunnerNodeSuite {
		return string(kind)
	}
	return ""
}

// vitestRegistrationIdentity is "" where the TS returns undefined.
func vitestRegistrationIdentity(name string) VitestRunnerIdentity {
	if name == "test" || name == "it" {
		return VitestRunnerIdentityTest
	}
	if name == "describe" || name == "suite" {
		return VitestRunnerIdentitySuite
	}
	return ""
}

// VitestRunnerImportIdentity returns a VitestRunnerIdentity or "vitest-module"; "" when undefined. member is nil when
// undefined.
func VitestRunnerImportIdentity(binding *ast.Symbol, member *string, typeChecker *checker.Checker) string {
	if len(binding.Declarations) == 0 {
		return ""
	}
	declaration := binding.Declarations[0]
	imported := optionRunnerImport(declaration, typeChecker)
	if imported != nil && imported.moduleName == "vitest" {
		return string(vitestRegistrationIdentity(imported.exportName))
	}
	name := ast.GetNameOfDeclaration(declaration)
	if name != nil {
		if module, ok := namespaceRunnerModule(name, typeChecker); ok && module == "vitest" {
			memberName := ""
			if member != nil {
				memberName = *member
			}
			if identity := vitestRegistrationIdentity(memberName); identity != "" {
				return string(identity)
			}
			return "vitest-module"
		}
	}
	return ""
}

func hasFocusedTestOptions(scan *testRunnerScan, node *ast.Node) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	arguments := tsx.Arguments(node)
	var first, second *ast.Node
	if len(arguments) > 0 {
		first = unwrapTestExpression(arguments[0])
	}
	if len(arguments) > 1 {
		second = unwrapTestExpression(arguments[1])
	}
	options := second
	if first != nil && ast.IsObjectLiteralExpression(first) {
		options = first
	}
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	if only, _ := readDirectOnlyOption(options.Properties()); !only {
		return false
	}
	runnerKind := optionRunnerKindOf(scan, node.Expression(), scan.typeChecker())
	if runnerKind == optionRunnerVitest {
		return options == second
	}
	return runnerKind == optionRunnerNodeTest || runnerKind == optionRunnerNodeSuite
}

// IsDirectFocusedTestModifier reports a direct `.only` call on a test runner.
func IsDirectFocusedTestModifier(node *ast.Node) bool {
	sourceFile := ast.GetSourceFileOfNode(node)
	return isDirectFocusedTestModifier(newTestRunnerScan(architecturequalitydata.IsolatedChecker(nil, sourceFile)), node)
}

func isDirectFocusedTestModifier(scan *testRunnerScan, node *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(node) || node.AsPropertyAccessExpression().QuestionDotToken != nil || node.Name().Text() != "only" {
		return false
	}
	call := node.Parent
	if !ast.IsCallExpression(call) || call.Expression() != node {
		return false
	}
	sourceFile := ast.GetSourceFileOfNode(node)
	return isFocusedMember(scan, node, runnerNamesOf(sourceFile)) &&
		optionRunnerKindOf(scan, node.Expression(), scan.typeChecker()) != "" &&
		!slices.ContainsFunc(tsx.Arguments(call), mayFocusAfterRemovingModifier)
}

func mayFocusAfterRemovingModifier(argument *ast.Node) bool {
	value := unwrapTestExpression(argument)
	if isPrimitiveLiteral(value) || ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		return false
	}
	if !ast.IsObjectLiteralExpression(value) {
		return true
	}
	if slices.ContainsFunc(value.Properties(), ast.IsAccessor) {
		return true
	}
	return !setsOnlyFalse(value) && slices.ContainsFunc(value.Properties(), func(property *ast.Node) bool { return mayDefineKey(property, "only") })
}

func findingAt(sourceFile *ast.SourceFile, file string, position int, ruleID string, message string) *rule.Finding {
	line, character := tsx.ECMALineAndCharacter(sourceFile, position)
	return rule.NewFinding(file, line+1, character+1, ruleID, message)
}

func isTestFile(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string) bool {
	return sharedmisc.TestPathKindInProject(fileSystem, sourceFile.FileName(), func(string) string { return file }) != sharedmisc.TestPathNone
}

// The hints use literal words bounded by \b. Keep one rune on either side
// so the same expression checks both boundaries without converting the file
// to runes for every occurrence of e.g. "only" within "readonly".
func hasWordHint(text string, pattern *jsre.Regexp, words ...string) bool {
	for _, word := range words {
		for offset := 0; offset < len(text); {
			index := strings.Index(text[offset:], word)
			if index < 0 {
				break
			}
			start := offset + index
			offset = start + len(word)
			_, before := utf8.DecodeLastRuneInString(text[:start])
			_, after := utf8.DecodeRuneInString(text[offset:])
			if pattern.Test(text[start-before : offset+after]) {
				return true
			}
		}
	}
	return false
}

func hasFocusedTestHint(text string) bool {
	return hasWordHint(text, focusedTestHint, "only", "fit", "fdescribe")
}

func checkFocusedTests(fileSystem vfs.FS, scan *testRunnerScan, sourceFile *ast.SourceFile, file string) []*rule.Finding {
	kind := sharedmisc.TestPathKindInProject(fileSystem, sourceFile.FileName(), func(string) string { return file })
	isTest := kind == sharedmisc.TestPathTestFile || kind == sharedmisc.TestPathTestDirectory || kind == sharedmisc.TestPathE2E ||
		sharedmisc.HasTestCaseFileName(file)
	if !isTest && (kind != sharedmisc.TestPathNone || !benchmarkFile.Test(file)) {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}
	runnerNames := map[string]bool{}
	if isTest {
		runnerNames = runnerNamesOf(sourceFile)
	}
	unlistedReason := sync.OnceValue(func() string { return unlistedSpecContext(fileSystem, sourceFile.FileName(), file) })
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !isFocusedMember(scan, node, runnerNames) &&
			!(isTest && (isJasmineFocusedCall(node) || hasFocusedTestOptions(scan, node))) {
			return
		}
		finding := findingAt(sourceFile, file, tsx.Start(sourceFile, node), "focused-test-committed",
			"A focused test (`.only`, `only: true`, `fit` or `fdescribe`) can make the runner skip other tests, so CI can pass without running the whole suite. Remove the focus before committing.")
		reason := focusModeContext(sourceFile, node)
		if reason == "" {
			reason = unlistedReason()
		}
		finding.SetIf(reason != "", "contextualReason", reason)
		findings = append(findings, finding)
	})
	return findings
}

// suppressionReason returns ok false where the TS returns undefined.
func suppressionReason(commentText string) (directive string, hasReason bool, ok bool) {
	lastNewline := strings.LastIndex(commentText, "\n")
	directivePattern := blockSuppressionDirective
	if strings.HasPrefix(commentText, "//") {
		directivePattern = lineSuppressionDirective
	}
	match := directivePattern.Exec(commentText[lastNewline+1:])
	if match == nil {
		return "", false, false
	}
	// Text after the directive counts as a reason only when it holds a word, so `-` or `*/` alone do not.
	directiveName, _ := match.Group(1)
	rest, _ := match.Group(2)
	afterDirective := blockCommentEnd.Replace(rest, func(*jsre.Match) string { return "" })
	// Earlier lines of a block comment may already explain the suppression.
	precedingLines := commentText[:max(lastNewline, 0)]
	return directiveName, wordCharacter.Test(afterDirective) || wordCharacter.Test(precedingLines), true
}

func hasInvalidTestCaseReason(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string, position int) bool {
	line := tsx.ECMALine(sourceFile, position)
	if line == 0 {
		return false
	}
	text := sourceFile.Text()
	starts := sourceFile.ECMALineMap()
	lineStart := int(starts[line])
	if jskit.Trim(text[lineStart:position]) != "" {
		return false
	}
	previousLine := jskit.TrimEnd(text[int(starts[line-1]):lineStart])
	match := invalidTestCaseReason.Exec(previousLine)
	if match == nil {
		return false
	}
	reason, _ := match.Group(1)
	return reason != "" && wordCharacter.Test(reason) && isTestFile(fileSystem, sourceFile, file)
}

func hasWatchedDirective(text string) bool {
	return strings.Contains(text, "@ts-") && watchedDirective.Test(text)
}

// A negative test can explain the expected error above the directive or above
// the call whose argument contains the suppressed property.
func describesInvalidCall(sourceFile *ast.SourceFile, comments []ast.CommentRange, index int) bool {
	if index == 0 || !startsItsLine(sourceFile, comments[index].Pos()) {
		return false
	}
	last := comments[index-1]
	if !startsItsLine(sourceFile, last.Pos()) || !invalidInputWords.Test(sourceFile.Text()[last.Pos():last.End()]) {
		return false
	}
	for current := index - 1; current >= 0; current-- {
		above := comments[current]
		if current < index-1 && (!startsItsLine(sourceFile, above.Pos()) ||
			tsx.ECMALine(sourceFile, above.End())+1 != tsx.ECMALine(sourceFile, comments[current+1].Pos())) {
			break
		}
		text := sourceFile.Text()[above.Pos():above.End()]
		if hasWatchedDirective(text) {
			break
		}
		if expectedFailureWords.Test(text) {
			nextLine := tsx.ECMALine(sourceFile, last.End()) + 1
			position := comments[index].Pos()
			return tsx.ECMALine(sourceFile, position) == nextLine || suppressedCallProperty(sourceFile, position, nextLine)
		}
	}
	return false
}

func suppressedCallProperty(sourceFile *ast.SourceFile, position, callLine int) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node.Pos() > position || node.End() <= position {
			return false
		}
		if !ast.IsPropertyAssignment(node) || tsx.Start(sourceFile, node) <= position {
			return node.ForEachChild(visit)
		}
		parent := node.Parent
		for ast.IsObjectLiteralExpression(parent) || ast.IsPropertyAssignment(parent) {
			parent = parent.Parent
		}
		if !ast.IsCallExpression(parent) {
			return false
		}
		start := tsx.Start(sourceFile, parent)
		return startsItsLine(sourceFile, start) && tsx.ECMALine(sourceFile, start) == callLine
	}
	return sourceFile.AsNode().ForEachChild(visit)
}

// A test setup may explain the React warning rather than the missing global declaration.
func explainsReactActFlag(source *ast.SourceFile, comments []ast.CommentRange, index int) bool {
	if index == 0 || !strings.Contains(source.Text(), "IS_REACT_ACT_ENVIRONMENT") {
		return false
	}
	above, directive := comments[index-1], comments[index]
	line := tsx.ECMALine(source, directive.Pos())
	if !startsItsLine(source, above.Pos()) || !startsItsLine(source, directive.Pos()) ||
		tsx.ECMALine(source, above.End()) != line-1 || !actWarning.Test(source.Text()[above.Pos():above.End()]) {
		return false
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsExpressionStatement(statement) || tsx.ECMALine(source, tsx.Start(source, statement)) != line+1 ||
			!ast.IsBinaryExpression(statement.Expression()) {
			continue
		}
		assignment := statement.Expression().AsBinaryExpression()
		return assignment.OperatorToken.Kind == ast.KindEqualsToken && assignment.Right.Kind == ast.KindTrueKeyword &&
			ast.IsPropertyAccessExpression(assignment.Left) && tsx.Text(source, assignment.Left) == "globalThis.IS_REACT_ACT_ENVIRONMENT"
	}
	return false
}

func checkSuppressionReasons(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string) []*rule.Finding {
	findings := []*rule.Finding{}
	comments := maintanalysis.CommentRangesOf(sourceFile)
	typeCases := documentedTypeCases(sourceFile, file, comments)
	for index, commentRange := range comments {
		directive, hasReason, ok := suppressionReason(sourceFile.Text()[commentRange.Pos():commentRange.End()])
		if !ok || hasReason {
			continue
		}
		if directive == "expect-error" && (typeCases[index] || hasInvalidTestCaseReason(fileSystem, sourceFile, file, commentRange.Pos())) {
			continue
		}
		if hasTypeReasonAbove(sourceFile, comments, index, directive) || hasTypeReasonBelow(sourceFile, comments, index) {
			continue
		}
		if directive == "ignore" && explainsFallthrough(sourceFile, comments, index) {
			continue
		}
		if directive == "expect-error" && (describesInvalidCall(sourceFile, comments, index) || assertsMissingField(sourceFile, commentRange)) &&
			isTestFile(fileSystem, sourceFile, file) {
			continue
		}
		finding := findingAt(sourceFile, file, commentRange.Pos(), "ts-suppression-without-reason",
			"`@ts-"+directive+"` silences the compiler with no explanation, so a later reader cannot tell whether the error is still real. Add the reason after the directive, or fix the type error.")
		if directive == "ignore" && explainsReactActFlag(sourceFile, comments, index) && isTestFile(fileSystem, sourceFile, file) {
			finding.Set("contextualReason", "The preceding comment explains why this test setup sets the React act environment flag.").
				Set("message", "The comment explains the React warning. Check whether the test globals now declare IS_REACT_ACT_ENVIRONMENT.")
		} else if directive == "expect-error" && isTestFile(fileSystem, sourceFile, file) && isNegativeTypeCase(sourceFile, commentRange) {
			finding.Set("contextualReason", negativeTypeCaseReason)
		}
		findings = append(findings, finding)
	}
	if len(findings) > 0 && fileExplainsSuppressions(sourceFile, comments) {
		return []*rule.Finding{}
	}
	return findings
}

func typeSafetyHygieneUnwrapParentheses(node *ast.Node) *ast.Node {
	if ast.IsParenthesizedExpression(node) {
		return typeSafetyHygieneUnwrapParentheses(node.Expression())
	}
	return node
}

func isTypeAssertion(node *ast.Node) bool {
	return ast.IsAsExpression(node) || ast.IsTypeAssertion(node)
}

func isDoubleAssertion(node *ast.Node) bool {
	if !isTypeAssertion(node) {
		return false
	}
	inner := typeSafetyHygieneUnwrapParentheses(node.Expression())
	if !isTypeAssertion(inner) {
		return false
	}
	innerType := ast.SkipTypeParentheses(inner.Type()).Kind
	return innerType == ast.KindUnknownKeyword || innerType == ast.KindAnyKeyword
}

// hasEnclosingTypeParameters tells whether targetsEnclosingTypeParameter can reach the type checker: the TS builds the
// isolated program only to resolve a type parameter's constraint or a value's type, and both need a type parameter in
// scope. A node without one is settled without a checker.
func hasEnclosingTypeParameters(node *ast.Node) bool {
	for ancestor := node.Parent; ancestor != nil; ancestor = ancestor.Parent {
		if (ast.IsFunctionLike(ancestor) || ast.IsClassLike(ancestor) || ast.IsInterfaceDeclaration(ancestor)) && len(ancestor.TypeParameters()) > 0 {
			return true
		}
	}
	return false
}

func hasDoubleAssertionHint(text string) bool {
	return hasWordHint(text, doubleAssertionTypeName, "unknown", "any") &&
		(strings.Contains(text, "<") || hasWordHint(text, doubleAssertionOpening, "as"))
}

func serializedDocumentValue(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindStringLiteral, ast.KindNumericLiteral, ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword:
		return true
	case ast.KindObjectLiteralExpression:
		for _, property := range node.Properties() {
			if !ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name()) || !serializedDocumentValue(property.Initializer()) {
				return false
			}
		}
	case ast.KindArrayLiteralExpression:
		for _, element := range node.Elements() {
			if !serializedDocumentValue(element) {
				return false
			}
		}
	default:
		return false
	}
	return true
}

func importsDocumentType(source *ast.SourceFile, local string) bool {
	for _, statement := range source.Statements.Nodes {
		if statement.Pos() >= generatedHeaderCharacters {
			break
		}
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if declaration.ImportClause == nil || !ast.IsStringLiteral(declaration.ModuleSpecifier) ||
			declaration.ModuleSpecifier.Text() != "@graphql-typed-document-node/core" {
			continue
		}
		bindings := declaration.ImportClause.AsImportClause().NamedBindings
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		for _, element := range bindings.Elements() {
			imported := element.AsImportSpecifier().PropertyName
			if imported == nil {
				imported = element.Name()
			}
			if element.Name().Text() == local && imported.Text() == "TypedDocumentNode" {
				return true
			}
		}
	}
	return false
}

// A generated GraphQL document is a serialized AST. Other casts on the same
// line or in the same module still need review.
func generatedDocument(source *ast.SourceFile, assertion *ast.Node) bool {
	if !ast.IsTypeReferenceNode(assertion.Type()) {
		return false
	}
	name := assertion.Type().AsTypeReferenceNode().TypeName
	if !ast.IsIdentifier(name) || (name.Text() != "DocumentNode" && name.Text() != "TypedDocumentNode") {
		return false
	}
	inner := typeSafetyHygieneUnwrapParentheses(assertion.Expression())
	value := typeSafetyHygieneUnwrapParentheses(inner.Expression())
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	header := source.Text()[:min(len(source.Text()), generatedHeaderCharacters)]
	if !codegenMarker.Test(header) || !importsDocumentType(source, name.Text()) {
		return false
	}
	var document, definitions bool
	for _, property := range value.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		key, _ := astkit.PropertyKey(property)
		switch key {
		case "kind":
			document = ast.IsStringLiteral(property.Initializer()) && property.Initializer().Text() == "Document"
		case "definitions":
			definitions = ast.IsArrayLiteralExpression(property.Initializer())
		}
	}
	return document && definitions && serializedDocumentValue(value)
}

func checkDoubleTypeAssertions(fileSystem vfs.FS, typeChecker func() *checker.Checker, sourceFile *ast.SourceFile, file string) []*rule.Finding {
	// Tests cast through `unknown` to build partial mocks, which is the accepted way to do it there.
	if !typeSafetyHygieneTypescriptFile.Test(file) || e2eTestDirectory.Test(file) || isTestFile(fileSystem, sourceFile, file) {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}
	support := sync.OnceValue(func() *testSupport { return testSupportOf(fileSystem, sourceFile, file) })
	dependencies := sync.OnceValue(func() map[string]bool {
		return installedDependencies(fileSystem, tspath.GetDirectoryPath(sourceFile.FileName()))
	})
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !isDoubleAssertion(node) {
			return
		}
		var isolatedTypeChecker *checker.Checker
		if hasEnclosingTypeParameters(node) {
			isolatedTypeChecker = typeChecker()
		}
		if architecture.TargetsEnclosingTypeParameter(isolatedTypeChecker, node) {
			return
		}
		if castsGlobalObject(sourceFile, node) {
			return
		}
		if writesPrismaJson(typeChecker, sourceFile, node) {
			return
		}
		finding := findingAt(sourceFile, file, tsx.Start(sourceFile, node), "double-type-assertion",
			"Casting through `unknown` or `any` to a second type turns the type checker off for this value, so a wrong shape fails at runtime instead. Narrow the value with a type guard or validate it, or fix the declared type.")
		if generatedDocument(sourceFile, node) {
			finding.Set("contextualReason", "This serialized GraphQL document is emitted by codegen. Review the generator.")
		} else if reason := support().reasonFor(node); reason != "" {
			finding.Set("contextualReason", reason)
		} else if castIsExplained(sourceFile, node, dependencies) {
			finding.Set("contextualReason", explainedCastReason)
		} else if reason := interopCastReason(typeChecker, node); reason != "" {
			finding.Set("contextualReason", reason)
		}
		findings = append(findings, finding)
	})
	return findings
}

// CheckTypeSafetyHygiene reports focused tests, suppression comments without reason, double type assertions and type
// escape hatches. It reads the file system (test-path probes), so it takes the leading fileSystem parameter.
func CheckTypeSafetyHygiene(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string) []*rule.Finding {
	return CheckTypeSafetyHygieneWithChecker(fileSystem, sourceFile, file, architecturequalitydata.IsolatedChecker(fileSystem, sourceFile))
}

// CheckTypeSafetyHygieneWithChecker is CheckTypeSafetyHygiene with the isolated program's type checker supplied by the
// caller. isolatedTypeChecker is evaluated on first use, once: a file that needs no symbol never builds one.
func CheckTypeSafetyHygieneWithChecker(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string, isolatedTypeChecker func() *checker.Checker) []*rule.Finding {
	// Each check has a necessary text hint. Avoid path classification and
	// project probes for checks that cannot contribute a finding.
	text := sourceFile.Text()
	focusedTests := hasFocusedTestHint(text)
	suppressions := hasWatchedDirective(text)
	doubleAssertions := hasDoubleAssertionHint(text)
	escapeHatches := hasEscapeHint(text)
	if !focusedTests && !suppressions && !doubleAssertions && !escapeHatches {
		return []*rule.Finding{}
	}
	if architecture.IsExcludedSource(file, sourceFile) {
		return []*rule.Finding{}
	}
	var typeChecker *checker.Checker
	once := func() *checker.Checker {
		if typeChecker == nil {
			typeChecker = isolatedTypeChecker()
		}
		return typeChecker
	}
	findings := []*rule.Finding{}
	if focusedTests {
		findings = append(findings, checkFocusedTests(fileSystem, newTestRunnerScan(once), sourceFile, file)...)
	}
	if suppressions {
		findings = append(findings, checkSuppressionReasons(fileSystem, sourceFile, file)...)
	}
	if doubleAssertions {
		findings = append(findings, checkDoubleTypeAssertions(fileSystem, once, sourceFile, file)...)
	}
	if escapeHatches {
		findings = append(findings, checkEscapeCandidates(fileSystem, sourceFile, file)...)
	}
	return findings
}
