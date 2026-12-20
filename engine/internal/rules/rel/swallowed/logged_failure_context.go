package swallowed

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Port of lib/reliability/logged-failure-context.ts: the contextualReason of a catch block that only logs.

var (
	derivedDisplayFunction = regexp.MustCompile(`^(?:(?:format|render)(?:[A-Z]\w*)?|build\w*(?:Table|Report|Message))$`)
	displayWording         = regexp.MustCompile(`(?i)\b(?:display|displaying|rendering|formatting)\b`)
	cacheInvalidationWord  = regexp.MustCompile(`(?i)\bcache invalidation\b`)
	invalidationMethod     = regexp.MustCompile(`^(?:del|delete|invalidate|evict)$`)
	cacheOrRedisName       = regexp.MustCompile(`(?i)cache|redis`)
	pleaseInstall          = regexp.MustCompile(`(?i)\bplease install\b`)
	packageSpecifier       = regexp.MustCompile(`^(?:@[\w.-]+/)?[\w-]`)
	messageSeparators      = regexp.MustCompile("[" + javaScriptWhitespace + "," + "`'\"" + "]+")
)

const (
	parsesInputReason         = "The try block parses input, so the logged failure may just mean no valid value was supplied."
	derivedDisplayReason      = "The failed operation formats diagnostic output. Check whether it affects the underlying operation."
	cacheInvalidationReason   = "This cache cleanup follows a completed operation whose original result is returned. Verify the stale-data policy."
	missingRegistrationReason = "The diagnostic explains how to install the missing registration dependency. Verify that startup can continue without it."
)

// parsesInput mirrors parsesInput: input that is not valid JSON or base64 usually just means "no value supplied", so
// the default stays in use.
func parsesInput(tryBlock *ast.Node) bool {
	found := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind != ast.KindCallExpression {
			return false
		}
		names := calleeNames(node)
		if strings.Join(names, ".") == "JSON.parse" || (len(names) > 0 && (names[0] == "atob" || names[0] == "decodeURIComponent")) {
			found = true
		}
		return false
	})
	return found
}

// singleDeclaration is `statement.declarationList.declarations` when a variable statement declares exactly one name,
// nil otherwise.
func singleDeclaration(statement *ast.Node) *ast.Node {
	if statement == nil || statement.Kind != ast.KindVariableStatement || len(declarationsOf(statement)) != 1 {
		return nil
	}
	return declarationsOf(statement)[0]
}

// logsDerivedDisplay mirrors logsDerivedDisplay.
func logsDerivedDisplay(block *ast.Node) bool {
	statements := statementsOf(block)
	if len(statements) != 2 || singleDeclaration(statements[0]) == nil || !isLoggingCall(statements[1]) {
		return false
	}
	declaration := singleDeclaration(statements[0])
	name := declaration.Name()
	initializer := unreparse(declaration.Initializer())
	if name.Kind != ast.KindIdentifier || initializer == nil || initializer.Kind != ast.KindCallExpression ||
		!javaScriptMatch(derivedDisplayFunction, lastName(calleeNames(initializer))) {
		return false
	}
	for _, argument := range argumentsOf(initializer) {
		if argument.Kind != ast.KindIdentifier && argument.Kind != ast.KindPropertyAccessExpression {
			return false
		}
	}
	log := callOf(statements[1])
	if log == nil || len(argumentsOf(log)) != 1 {
		return false
	}
	display := argumentsOf(log)[0]
	value := display
	if display.Kind == ast.KindCallExpression && len(argumentsOf(display)) == 0 &&
		display.Expression().Kind == ast.KindPropertyAccessExpression && display.Expression().Name().Text() == "toString" {
		value = display.Expression().Expression()
	}
	return value.Kind == ast.KindIdentifier && value.Text() == name.Text()
}

// logsCacheInvalidation mirrors logsCacheInvalidation.
func logsCacheInvalidation(context *rule.Context, tryStatement *ast.Node) bool {
	parent := parentOf(tryStatement)
	if context.Checker == nil || !isKind(parent, ast.KindBlock) {
		return false
	}
	siblings := statementsOf(parent)
	previous := elementAt(siblings, indexOf(siblings, tryStatement)-1)
	next := nextStatement(tryStatement)
	if singleDeclaration(previous) == nil ||
		previous.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst == 0 ||
		!isKind(next, ast.KindReturnStatement) || !isKind(unreparse(next.Expression()), ast.KindIdentifier) {
		return false
	}
	declaration := singleDeclaration(previous)
	name := declaration.Name()
	initializer := unreparse(declaration.Initializer())
	if name.Kind != ast.KindIdentifier || name.Text() != unreparse(next.Expression()).Text() ||
		!isKind(initializer, ast.KindAwaitExpression) {
		return false
	}
	steps := statementsOf(tryStatement.AsTryStatement().TryBlock)
	finalStep := last(steps)
	if finalStep == nil || finalStep.Kind != ast.KindExpressionStatement ||
		!isKind(unreparse(finalStep.Expression()), ast.KindAwaitExpression) ||
		!everyStatement(steps[:len(steps)-1], func(step *ast.Node) bool { return step.Kind == ast.KindVariableStatement }) {
		return false
	}
	batch := callOf(finalStep)
	if batch == nil || batch.Expression().Kind != ast.KindPropertyAccessExpression ||
		batch.Expression().Name().Text() != "allSettled" ||
		!isUnshadowedGlobal(context.Checker, batch.Expression().Expression(), "Promise") {
		return false
	}
	jobs := elementAt(argumentsOf(batch), 0)
	if jobs == nil || jobs.Kind != ast.KindCallExpression || lastName(calleeNames(jobs)) != "map" {
		return false
	}
	mapper := elementAt(argumentsOf(jobs), 0)
	if mapper == nil || mapper.Kind != ast.KindArrowFunction || mapper.Body().Kind != ast.KindCallExpression {
		return false
	}
	chain := calleeNames(mapper.Body())
	return javaScriptMatch(invalidationMethod, lastName(chain)) &&
		slices.ContainsFunc(chain, func(part string) bool { return javaScriptMatch(cacheOrRedisName, part) })
}

// adjacentRegisterBinding mirrors adjacentRegisterBinding: standalone JavaScript scans have no checker, so it only
// accepts a directly preceding const destructure, where no intervening scope or assignment can change its meaning.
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
	if !isKind(previous, ast.KindVariableStatement) || previous.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	declaration := elementAt(declarationsOf(previous), 0)
	if declaration == nil || declaration.Name().Kind != ast.KindObjectBindingPattern {
		return nil
	}
	for _, binding := range declaration.Name().AsBindingPattern().Elements.Nodes {
		element := binding.AsBindingElement()
		if element.DotDotDotToken == nil && unreparse(element.Initializer) == nil && isIdentifierNamed(binding.Name(), name) {
			return binding
		}
	}
	return nil
}

// explainsMissingModule mirrors explainsMissingModule.
func explainsMissingModule(context *rule.Context, block *ast.Node, message string) bool {
	statements := statementsOf(block)
	if len(statements) != 1 || callOf(statements[0]) == nil {
		return false
	}
	register := callOf(statements[0])
	if register.Expression().Kind != ast.KindIdentifier || !javaScriptMatch(pleaseInstall, message) {
		return false
	}
	var binding *ast.Node
	if context.Checker != nil {
		if symbol := context.Checker.GetSymbolAtLocation(register.Expression()); symbol != nil {
			binding = symbol.ValueDeclaration
		}
	} else {
		binding = adjacentRegisterBinding(block, register.Expression().Text())
	}
	if binding == nil || binding.Kind != ast.KindBindingElement {
		return false
	}
	boundName := binding.AsBindingElement().PropertyName
	if boundName == nil {
		boundName = binding.Name()
	}
	if context.NodeText(boundName) != "register" {
		return false
	}
	declaration := binding.Parent.Parent
	if declaration.Kind != ast.KindVariableDeclaration || !isKind(unreparse(declaration.Initializer()), ast.KindAwaitExpression) {
		return false
	}
	module := unreparse(declaration.Initializer()).Expression()
	if module.Kind != ast.KindCallExpression || module.Expression().Kind != ast.KindImportKeyword {
		return false
	}
	specifier := elementAt(argumentsOf(module), 0)
	if specifier == nil || !ast.IsStringLiteralLike(specifier) || specifier.Text() != "node:module" {
		return false
	}
	loader := elementAt(argumentsOf(register), 0)
	if loader == nil || !ast.IsStringLiteralLike(loader) || !javaScriptMatch(packageSpecifier, loader.Text()) {
		return false
	}
	return slices.Contains(messageSeparators.Split(message, -1), packageNameOf(loader.Text()))
}

// packageNameOf is `text.split('/').slice(0, text.startsWith('@') ? 2 : 1).join('/')`.
func packageNameOf(specifier string) string {
	segments := strings.Split(specifier, "/")
	count := 1
	if strings.HasPrefix(specifier, "@") {
		count = 2
	}
	return strings.Join(segments[:min(count, len(segments))], "/")
}

// loggedFailureContext mirrors loggedFailureContext: the contextualReason of a catch block that only logs, "" where
// TypeScript returns undefined.
func loggedFailureContext(context *rule.Context, clause *ast.Node) string {
	tryStatement := parentOf(clause)
	block := tryStatement.AsTryStatement().TryBlock
	if parsesInput(block) {
		return parsesInputReason
	}
	log := callOf(statementsOf(clause.AsCatchClause().Block)[0])
	if log == nil {
		return ""
	}
	message := messageText(log)
	if javaScriptMatch(displayWording, message) && logsDerivedDisplay(block) {
		return derivedDisplayReason
	}
	if javaScriptMatch(cacheInvalidationWord, message) && logsCacheInvalidation(context, tryStatement) {
		return cacheInvalidationReason
	}
	if explainsMissingModule(context, block, message) {
		return missingRegistrationReason
	}
	return ""
}
