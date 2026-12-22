// Port of lib/reliability/logged-failure-context.ts.
package coreresource2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var derivedDisplayFunction = jsre.MustCompile(`^(?:(?:format|render)(?:[A-Z]\w*)?|build\w*(?:Table|Report|Message))$`, "")
var displayWording = jsre.MustCompile(`\b(?:display|displaying|rendering|formatting)\b`, "i")
var cacheInvalidationWording = jsre.MustCompile(`\bcache invalidation\b`, "i")
var invalidationMethod = jsre.MustCompile(`^(?:del|delete|invalidate|evict)$`, "")
var cacheOrRedisName = jsre.MustCompile(`cache|redis`, "i")
var pleaseInstall = jsre.MustCompile(`\bplease install\b`, "i")
var packageSpecifier = jsre.MustCompile(`^(?:@[\w.-]+\/)?[\w-]`, "")
var messageSeparators = jsre.MustCompile("[\\s,`'\"]+", "")

// Input that is not valid JSON or base64 usually just means "no value supplied", so the default
// stays in use.
func parsesInput(tryBlock *ast.Node) bool {
	found := false
	relmisc.WalkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind != ast.KindCallExpression {
			return false
		}
		names := CalleeNames(node)
		if strings.Join(names, ".") == "JSON.parse" || (len(names) > 0 && (names[0] == "atob" || names[0] == "decodeURIComponent")) {
			found = true
		}
		return false
	}, nil)
	return found
}

// singleDeclaration is the only declaration of a variable statement that declares exactly one name; nil otherwise.
func singleDeclaration(statement *ast.Node) *ast.Node {
	if statement == nil || statement.Kind != ast.KindVariableStatement {
		return nil
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 {
		return nil
	}
	return declarations[0]
}

func logsDerivedDisplay(block *ast.Node) bool {
	statements := statementsOf(block)
	if len(statements) != 2 || singleDeclaration(statements[0]) == nil || !IsLoggingCall(statements[1]) {
		return false
	}
	setup, output := statements[0], statements[1]
	declaration := singleDeclaration(setup)
	name := declaration.Name()
	initializer := tsx.Unreparse(declaration.Initializer())
	if name.Kind != ast.KindIdentifier ||
		initializer == nil ||
		initializer.Kind != ast.KindCallExpression ||
		!derivedDisplayFunction.Test(lastName(CalleeNames(initializer))) {
		return false
	}
	for _, argument := range astkit.Arguments(initializer) {
		if argument.Kind != ast.KindIdentifier && argument.Kind != ast.KindPropertyAccessExpression {
			return false
		}
	}
	log := CallOf(output)
	if log == nil || len(astkit.Arguments(log)) != 1 {
		return false
	}
	display := astkit.Arguments(log)[0]
	value := display
	if display.Kind == ast.KindCallExpression &&
		len(astkit.Arguments(display)) == 0 &&
		expressionOf(display).Kind == ast.KindPropertyAccessExpression &&
		expressionOf(display).Name().Text() == "toString" {
		value = expressionOf(expressionOf(display))
	}
	return value.Kind == ast.KindIdentifier && value.Text() == name.Text()
}

// checker is nil where the TS omits it.
func logsCacheInvalidation(statement *ast.Node, typeChecker *checker.Checker) bool {
	if typeChecker == nil || !isKind(parentOf(statement), ast.KindBlock) {
		return false
	}
	siblings := statementsOf(parentOf(statement))
	previous := elementAt(siblings, indexOf(siblings, statement)-1)
	next := NextStatement(statement)
	if singleDeclaration(previous) == nil ||
		previous.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst == 0 ||
		next == nil ||
		next.Kind != ast.KindReturnStatement ||
		expressionOf(next) == nil ||
		expressionOf(next).Kind != ast.KindIdentifier {
		return false
	}
	declaration := singleDeclaration(previous)
	name := declaration.Name()
	initializer := tsx.Unreparse(declaration.Initializer())
	if name.Kind != ast.KindIdentifier ||
		name.Text() != expressionOf(next).Text() ||
		initializer == nil ||
		initializer.Kind != ast.KindAwaitExpression {
		return false
	}
	steps := statementsOf(statement.AsTryStatement().TryBlock)
	finalStep := lastNode(steps)
	if finalStep == nil ||
		finalStep.Kind != ast.KindExpressionStatement ||
		expressionOf(finalStep).Kind != ast.KindAwaitExpression ||
		slices.ContainsFunc(steps[:len(steps)-1], func(step *ast.Node) bool { return step.Kind != ast.KindVariableStatement }) {
		return false
	}
	batch := CallOf(finalStep)
	if batch == nil ||
		expressionOf(batch).Kind != ast.KindPropertyAccessExpression ||
		expressionOf(batch).Name().Text() != "allSettled" ||
		!coresyntaxast.IsUnshadowedGlobal(expressionOf(expressionOf(batch)), "Promise", typeChecker) {
		return false
	}
	jobs := astkit.Argument(batch, 0)
	if jobs == nil || jobs.Kind != ast.KindCallExpression || lastName(CalleeNames(jobs)) != "map" {
		return false
	}
	mapper := astkit.Argument(jobs, 0)
	if mapper == nil || mapper.Kind != ast.KindArrowFunction || tsx.Unreparse(mapper.Body()).Kind != ast.KindCallExpression {
		return false
	}
	chain := CalleeNames(tsx.Unreparse(mapper.Body()))
	return invalidationMethod.Test(lastName(chain)) &&
		slices.ContainsFunc(chain, func(part string) bool { return cacheOrRedisName.Test(part) })
}

// Standalone JavaScript scans have no checker. Only accept a directly preceding
// const destructure so no intervening scope or assignment can change its meaning.
// Returns nil where the TS returns undefined.
func adjacentRegisterBinding(block *ast.Node, name string) *ast.Node {
	owner := parentOf(block)
	if !isKind(owner, ast.KindTryStatement) {
		return nil
	}
	scope := parentOf(owner)
	if !isBlockOrSourceFile(scope) {
		return nil
	}
	siblings := statementsOf(scope)
	previous := elementAt(siblings, indexOf(siblings, owner)-1)
	if previous == nil || previous.Kind != ast.KindVariableStatement || previous.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	declaration := elementAt(previous.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes, 0)
	if declaration == nil || declaration.Name().Kind != ast.KindObjectBindingPattern {
		return nil
	}
	for _, binding := range declaration.Name().AsBindingPattern().Elements.Nodes {
		if binding.AsBindingElement().DotDotDotToken == nil &&
			tsx.Unreparse(binding.Initializer()) == nil &&
			binding.Name() != nil && binding.Name().Kind == ast.KindIdentifier && binding.Name().Text() == name {
			return binding
		}
	}
	return nil
}

// checker is nil where the TS omits it.
func explainsMissingModule(block *ast.Node, message string, typeChecker *checker.Checker) bool {
	statements := statementsOf(block)
	var register *ast.Node
	if len(statements) == 1 {
		register = CallOf(statements[0])
	}
	if register == nil || expressionOf(register).Kind != ast.KindIdentifier || !pleaseInstall.Test(message) {
		return false
	}
	var binding *ast.Node
	if typeChecker != nil {
		if symbol := typeChecker.GetSymbolAtLocation(expressionOf(register)); symbol != nil {
			binding = symbol.ValueDeclaration
		}
	} else {
		binding = adjacentRegisterBinding(block, expressionOf(register).Text())
	}
	if binding == nil || binding.Kind != ast.KindBindingElement {
		return false
	}
	boundName := binding.AsBindingElement().PropertyName
	if boundName == nil {
		boundName = binding.Name()
	}
	if nodeText(boundName) != "register" {
		return false
	}
	declaration := binding.Parent.Parent
	if declaration.Kind != ast.KindVariableDeclaration ||
		tsx.Unreparse(declaration.Initializer()) == nil ||
		tsx.Unreparse(declaration.Initializer()).Kind != ast.KindAwaitExpression {
		return false
	}
	module := expressionOf(tsx.Unreparse(declaration.Initializer()))
	if module.Kind != ast.KindCallExpression || expressionOf(module).Kind != ast.KindImportKeyword {
		return false
	}
	specifier := astkit.Argument(module, 0)
	if specifier == nil || !ast.IsStringLiteralLike(specifier) || specifier.Text() != "node:module" {
		return false
	}
	loader := astkit.Argument(register, 0)
	if loader == nil || !ast.IsStringLiteralLike(loader) || !packageSpecifier.Test(loader.Text()) {
		return false
	}
	segments := strings.Split(loader.Text(), "/")
	count := 1
	if strings.HasPrefix(loader.Text(), "@") {
		count = 2
	}
	packageName := strings.Join(segments[:min(count, len(segments))], "/")
	return slices.Contains(messageSeparators.Split(message), packageName)
}

// checker is nil where the TS omits it. The bool is false where the TS returns undefined.
func LoggedFailureContext(clause *ast.Node, checker *checker.Checker) (string, bool) {
	tryStatement := parentOf(clause)
	block := tryStatement.AsTryStatement().TryBlock
	if parsesInput(block) {
		return "The try block parses input, so the logged failure may just mean no valid value was supplied.", true
	}
	log := CallOf(statementsOf(clause.AsCatchClause().Block)[0])
	if log == nil {
		return "", false
	}
	message := MessageText(log)
	if displayWording.Test(message) && logsDerivedDisplay(block) {
		return "The failed operation formats diagnostic output. Check whether it affects the underlying operation.", true
	}
	if cacheInvalidationWording.Test(message) && logsCacheInvalidation(tryStatement, checker) {
		return "This cache cleanup follows a completed operation whose original result is returned. Verify the stale-data policy.", true
	}
	if explainsMissingModule(block, message, checker) {
		return "The diagnostic explains how to install the missing registration dependency. Verify that startup can continue without it.", true
	}
	return "", false
}
