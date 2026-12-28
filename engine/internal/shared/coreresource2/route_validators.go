package coreresource2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ROUTE_METHODS and VALIDATOR_BUILDERS are only tested for membership.
var routeMethods = map[string]bool{"get": true, "post": true, "put": true, "patch": true, "delete": true, "all": true, "use": true, "head": true, "options": true}

// A whole word of the name, so `userValidator` and `validate_body` count but `invalidateCache` does not.
var validatorWord = jsre.MustCompile(`^validat(?:e|ed|es|ing|ion|ions|or|ors)$`, "")

// express-validator and celebrate builders: `body('email').isEmail()`.
var validatorBuilders = map[string]bool{"body": true, "param": true, "query": true, "check": true, "checkSchema": true, "celebrate": true}

const ROUTE_VALIDATOR_REASON = "A middleware registered before this handler is named as a validator, so the request may already be checked; confirm it covers the fields read here."

var lowerThenUpper = jsre.MustCompile(`([a-z0-9])([A-Z])`, "g")
var upperRunThenWord = jsre.MustCompile(`([A-Z]+)([A-Z][a-z])`, "g")
var nonAlphanumeric = jsre.MustCompile(`[^A-Za-z0-9]+`, "")

// splitWords replaces each match with its two groups apart: `'$1 $2'`.
func splitWords(name string, pattern *jsre.Regexp) string {
	return pattern.Replace(name, func(match *jsre.Match) string {
		first, _ := match.Group(1)
		second, _ := match.Group(2)
		return first + " " + second
	})
}

func nameWords(name string) []string {
	words := nonAlphanumeric.Split(splitWords(splitWords(name, lowerThenUpper), upperRunThenWord))
	for index, word := range words {
		words[index] = jskit.ToLowerCase(word)
	}
	return words
}

func isValidatorName(name string) bool {
	return slices.ContainsFunc(nameWords(name), validatorWord.Test)
}

func isExportOnly(entry *ast.Node) bool {
	return isKind(parentOf(entry), ast.KindExportSpecifier) || isKind(parentOf(entry), ast.KindExportAssignment)
}

func namesValidator(node *ast.Node) bool {
	value := node
	if ast.IsExpression(node) {
		value = ast.SkipOuterExpressions(node, ast.OEKAll)
	}
	switch value.Kind {
	case ast.KindIdentifier:
		return isValidatorName(value.Text())
	case ast.KindPropertyAccessExpression:
		return isValidatorName(value.Name().Text()) || namesValidator(expressionOf(value))
	case ast.KindArrayLiteralExpression:
		return slices.ContainsFunc(value.Elements(), namesValidator)
	case ast.KindCallExpression:
		// A builder counts only when called: `cache(query)` passes the name as a value.
		callee := ast.SkipOuterExpressions(value.Expression(), ast.OEKAll)
		if callee.Kind == ast.KindIdentifier && validatorBuilders[callee.Text()] {
			return true
		}
		return namesValidator(expressionOf(value)) || slices.ContainsFunc(astkit.Arguments(value), namesValidator)
	}
	return false
}

// "" where the TS returns undefined.
func functionName(function *ast.Node) string {
	if function.Kind == ast.KindFunctionDeclaration {
		if name := function.Name(); name != nil {
			return name.Text()
		}
		return ""
	}
	declaration := parentOf(function)
	if isKind(declaration, ast.KindVariableDeclaration) && declaration.Name().Kind == ast.KindIdentifier {
		return declaration.Name().Text()
	}
	return ""
}

// The block, module or function whose names include the handler's own name. Returns nil where the TS returns
// undefined.
func declaringScope(function *ast.Node) *ast.Node {
	holder := function
	if function.Kind != ast.KindFunctionDeclaration {
		holder = nil
		if grandparent := parentOf(parentOf(function)); grandparent != nil {
			holder = parentOf(grandparent)
		}
	}
	if holder == nil {
		return nil
	}
	return parentOf(holder)
}

func declaresName(scope *ast.Node, name string) bool {
	if ast.IsFunctionLike(scope) {
		return slices.ContainsFunc(tsx.Parameters(scope), func(parameter *ast.Node) bool {
			return parameter.Name().Kind == ast.KindIdentifier && parameter.Name().Text() == name
		})
	}
	if scope.Kind != ast.KindBlock && scope.Kind != ast.KindSourceFile {
		return false
	}
	return slices.ContainsFunc(statementsOf(scope), func(statement *ast.Node) bool {
		if statement.Kind == ast.KindFunctionDeclaration {
			if statementName := statement.Name(); statementName != nil && statementName.Text() == name {
				return true
			}
		}
		return statement.Kind == ast.KindVariableStatement &&
			slices.ContainsFunc(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes, func(declaration *ast.Node) bool {
				return declaration.Name().Kind == ast.KindIdentifier && declaration.Name().Text() == name
			})
	})
}

// The reference reaches the handler's declaration without a nearer declaration of the same name in between.
func refersTo(reference *ast.Node, name string, scope *ast.Node) bool {
	parent := parentOf(reference)
	if (parent.Kind == ast.KindPropertyAccessExpression || parent.Kind == ast.KindPropertyAssignment) && parent.Name() == reference {
		return false
	}
	for current := parent; current != nil; current = parentOf(current) {
		if current == scope {
			return true
		}
		if declaresName(current, name) {
			return false
		}
	}
	return false
}

// The handler as it appears in a route registration: itself, or `wrapper(handler)` such as `asyncMiddleware(handler)`.
func registrationEntries(function *ast.Node) []*ast.Node {
	name := functionName(function)
	scope := declaringScope(function)
	if name == "" || scope == nil {
		return []*ast.Node{function}
	}
	entries := []*ast.Node{function}
	sameName, _ := sharedmisc.IdentifiersByName(sourceFileOf(function).AsNode()).Get(name)
	for _, reference := range sameName {
		if parentOf(reference) != function && parentOf(reference).Kind != ast.KindVariableDeclaration && refersTo(reference, name, scope) {
			entries = append(entries, reference)
		}
	}
	return entries
}

func unwrapped(entry *ast.Node) *ast.Node {
	call := parentOf(entry)
	isWrapper := call != nil &&
		call.Kind == ast.KindCallExpression &&
		expressionOf(call).Kind == ast.KindIdentifier &&
		len(astkit.Arguments(call)) == 1 &&
		astkit.Argument(call, 0) == entry &&
		(isKind(parentOf(call), ast.KindCallExpression) || isKind(parentOf(call), ast.KindArrayLiteralExpression))
	if isWrapper {
		return call
	}
	return entry
}

// sliceBefore is list.slice(0, list.findIndex(item => item === handler)): an absent handler gives -1, which slice
// reads from the end.
func sliceBefore(list []*ast.Node, handler *ast.Node) []*ast.Node {
	end := indexOf(list, handler)
	if end < 0 {
		end = max(len(list)+end, 0)
	}
	return list[:end]
}

// The middleware registered before the handler; ok is false where the TS returns undefined, when this entry is not a
// route registration.
func middlewareBefore(entry *ast.Node) (middleware []*ast.Node, ok bool) {
	handler := unwrapped(entry)
	container := parentOf(handler)
	if container == nil {
		return nil, false
	}
	if container.Kind == ast.KindArrayLiteralExpression {
		return sliceBefore(container.Elements(), handler), true
	}
	if container.Kind != ast.KindCallExpression || expressionOf(container).Kind != ast.KindPropertyAccessExpression {
		return nil, false
	}
	if !routeMethods[expressionOf(container).Name().Text()] {
		return nil, false
	}
	return sliceBefore(astkit.Arguments(container), handler), true
}

// Whether the code runs in a handler registered after a middleware whose name says it validates the request, as in
// `router.post('/', userValidator, handler)` or `[body('id').isInt(), handler]`. The name is evidence, not proof.
// A handler shared by several routes counts only when every registration has such a middleware.
func IsBehindValidatorMiddleware(node *ast.Node) bool {
	for current := parentOf(node); current != nil; current = parentOf(current) {
		if !ast.IsFunctionLike(current) {
			continue
		}
		registrations := middlewarePerRegistration(current)
		if len(registrations) > 0 && !slices.ContainsFunc(registrations, func(middleware []*ast.Node) bool {
			return !slices.ContainsFunc(middleware, namesValidator)
		}) {
			return true
		}
	}
	return false
}

// middlewarePerRegistration lists the middleware in front of handler at each use that runs it.
func middlewarePerRegistration(handler *ast.Node) [][]*ast.Node {
	// Any other use of the handler, such as a direct call, reaches it with no middleware in front;
	// exporting it does not call it.
	registrations := [][]*ast.Node{}
	for _, entry := range registrationEntries(handler) {
		middleware, registered := middlewareBefore(entry)
		if !registered {
			if entry == handler || isExportOnly(entry) {
				continue
			}
			middleware = []*ast.Node{}
		}
		registrations = append(registrations, middleware)
	}
	return registrations
}
