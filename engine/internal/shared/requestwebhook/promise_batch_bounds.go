package requestwebhook

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// fixedPushCount returns ok false where the TypeScript returns undefined.
func fixedPushCount(reference *ast.Node, scope *ast.Node, typeChecker *checker.Checker) (int, bool) {
	member := tsx.Parent(reference)
	if !ast.IsPropertyAccessExpression(member) || tsx.Unreparse(member.Expression()) != reference || member.Name().Text() != "push" {
		return 0, false
	}
	call := tsx.Parent(member)
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != member || !ast.IsExpressionStatement(tsx.Parent(call)) {
		return 0, false
	}
	// A direct statement in a block, conditional or try statement runs at most once per entry into the declaring block.
	for owner := tsx.Parent(tsx.Parent(call)); owner != scope; owner = tsx.Parent(owner) {
		if !ast.IsBlock(owner) && !ast.IsIfStatement(owner) && !ast.IsTryStatement(owner) {
			return 0, false
		}
	}
	for _, argument := range tsx.Arguments(call) {
		if ast.IsSpreadElement(argument) {
			return 0, false
		}
	}
	if owner, ok := collections.StandardInterface(call, typeChecker); !ok || owner != "Array" {
		return 0, false
	}
	return len(tsx.Arguments(call)), true
}

// fixedInitializerSize returns ok false where the TypeScript returns undefined.
func fixedInitializerSize(source *ast.Node, typeChecker *checker.Checker) (int, bool) {
	if ast.IsArrayLiteralExpression(source) {
		for _, element := range source.Elements() {
			if ast.IsSpreadElement(element) {
				return 0, false
			}
		}
		return len(source.Elements()), true
	}
	if !ast.IsCallExpression(source) {
		return 0, false
	}
	factory := sharedmisc.UnwrapExpression(source.Expression())
	if !ast.IsArrowFunction(factory) || !ast.IsBlock(factory.Body()) ||
		(factory.Modifiers() != nil && len(factory.Modifiers().Nodes) > 0) {
		return 0, false
	}
	statements := tsx.Statements(factory.Body())
	if len(statements) == 0 {
		return 0, false
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil || !ast.IsIdentifier(tsx.Unreparse(last.Expression())) {
		return 0, false
	}
	result := tsx.Unreparse(last.Expression())
	var declaration *ast.Node
	if symbol := requestsql.ValueSymbol(result, typeChecker); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || tsx.FindAncestor(declaration, ast.IsFunctionLike) != factory {
		return 0, false
	}
	// Earlier exits may only return an empty list. Never trust a result that can
	// escape into a helper or grow in a loop.
	if requestsql.ContainsMatchingNode(factory.Body(), func(node *ast.Node) bool {
		return ast.IsReturnStatement(node) &&
			node != last &&
			(node.Expression() == nil || !ast.IsArrayLiteralExpression(node.Expression()) || len(node.Expression().Elements()) > 0)
	}, true) {
		return 0, false
	}
	initial := requestsql.ConstSource(result, typeChecker)
	if initial != nil && ast.IsArrayLiteralExpression(initial) {
		return fixedListSize(result, initial, typeChecker)
	}
	return 0, false
}

// fixedListSize returns ok false where the TypeScript returns undefined.
func fixedListSize(identifier *ast.Node, source *ast.Node, typeChecker *checker.Checker) (int, bool) {
	count, ok := fixedInitializerSize(source, typeChecker)
	if !ok {
		return 0, false
	}
	binding := requestsql.ValueSymbol(identifier, typeChecker)
	var declaration *ast.Node
	if binding != nil {
		declaration = binding.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return 0, false
	}
	scope := tsx.Parent(tsx.Parent(tsx.Parent(declaration)))
	if !ast.IsBlock(scope) {
		return 0, false
	}
	// Count every append site, even in exclusive branches, for a conservative upper bound.
	references, _ := sharedmisc.IdentifiersByName(scope).Get(identifier.Text())
	for _, reference := range references {
		if reference == declaration.Name() || reference == identifier || requestsql.ValueSymbol(reference, typeChecker) != binding {
			continue
		}
		appended, found := fixedPushCount(reference, scope, typeChecker)
		if !found {
			return 0, false
		}
		count += appended
		if count > collections.SmallLiteralLimit {
			return 0, false
		}
	}
	if count <= collections.SmallLiteralLimit {
		return count, true
	}
	return 0, false
}

func IsSmallLiteralWithFixedPushes(identifier *ast.Node, checkerAdapter *checker.Checker) bool {
	source := requestsql.ConstSource(identifier, checkerAdapter)
	if source == nil {
		return false
	}
	_, ok := fixedListSize(identifier, source, checkerAdapter)
	return ok
}

// ConfiguredBatchReason returns ok false where the TypeScript returns undefined.
func ConfiguredBatchReason(input *ast.Node, checkerAdapter *checker.Checker) (string, bool) {
	if !ast.IsCallExpression(input) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(input.Expression())) ||
		tsx.Unreparse(input.Expression()).Name().Text() != "map" {
		return "", false
	}
	source := tsx.Unreparse(tsx.Unreparse(input.Expression()).Expression())
	if ast.IsIdentifier(source) {
		symbol := checkerAdapter.GetSymbolAtLocation(source)
		if symbol == nil || symbol.Flags&ast.SymbolFlagsAlias == 0 {
			return "", false
		}
		declaration := checkerAdapter.GetAliasedSymbol(symbol).ValueDeclaration
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
			return "", false
		}
		initial := declaration.Initializer()
		uses, _ := sharedmisc.IdentifiersByName(ast.GetSourceFileOfNode(source).AsNode()).Get(source.Text())
		for _, use := range uses {
			if use != source && !ast.IsImportSpecifier(tsx.Parent(use)) && requestsql.ValueSymbol(use, checkerAdapter) == symbol {
				return "", false
			}
		}
		if isSmallLiteralList(initial) {
			return "This imported list starts with a small number of literal keys. Check whether callers can grow it before scheduling work.", true
		}
		return "", false
	}
	if !ast.IsPropertyAccessExpression(source) || tsx.Unreparse(source.Expression()).Kind != ast.KindThisKeyword {
		return "", false
	}
	var field *ast.Node
	if symbol := checkerAdapter.GetSymbolAtLocation(source.Name()); symbol != nil {
		field = symbol.ValueDeclaration
	}
	if field == nil || !ast.IsParameterDeclaration(field) || !ast.IsConstructorDeclaration(tsx.Parent(field)) {
		return "", false
	}
	for _, decorator := range field.Decorators() {
		call := tsx.Unreparse(decorator.Expression())
		if !ast.IsCallExpression(call) {
			continue
		}
		binding := coresyntaxast.ResolveImportedBinding(tsx.Unreparse(call.Expression()), checkerAdapter, nil)
		if binding != nil && binding.Module == "@nestjs/common" && binding.Exported != nil && *binding.Exported == "Inject" {
			return "The collection is injected at construction. Verify the configured provider count and whether the list can grow at runtime.", true
		}
	}
	return "", false
}

// isSmallLiteralList reports whether the value is a short array of string literals.
func isSmallLiteralList(value *ast.Node) bool {
	if value == nil || !ast.IsArrayLiteralExpression(value) || len(value.Elements()) > collections.SmallLiteralLimit {
		return false
	}
	for _, element := range value.Elements() {
		if !ast.IsStringLiteralLike(element) {
			return false
		}
	}
	return true
}
