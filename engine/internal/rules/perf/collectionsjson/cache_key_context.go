// Port of lib/performance/collections/cache-key-context.ts.
package collectionsjson

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func configuredList(list *ast.Node, typeChecker *checker.Checker) bool {
	literal := list
	if ast.IsIdentifier(list) {
		literal = nil
		if constant := collections.UnchangedConstant(list, typeChecker); constant != nil {
			literal = tsx.Unreparse(constant.Binding.Initializer())
		}
	}
	if literal == nil || !ast.IsArrayLiteralExpression(literal) {
		return false
	}
	for _, element := range literal.Elements() {
		if !ast.IsStringLiteralLike(tsx.Unreparse(element)) {
			return false
		}
	}
	return true
}

// Only the checked value and a literal fallback can reach the key. Checking a related
// resource lookup does not constrain the key used to cache the result.
func selectedValue(value *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsConditionalExpression(value) {
		return false
	}
	conditional := value.AsConditionalExpression()
	whenFalse := tsx.Unreparse(conditional.WhenFalse)
	if !ast.IsStringLiteralLike(whenFalse) {
		return false
	}
	test := tsx.Unreparse(conditional.Condition)
	if !ast.IsCallExpression(test) {
		return false
	}
	testCallee := tsx.Unreparse(test.Expression())
	if !ast.IsPropertyAccessExpression(testCallee) {
		return false
	}
	arguments := tsx.Arguments(test)
	if testCallee.Name().Text() != "includes" || len(arguments) != 1 {
		return false
	}
	argument := tsx.Unreparse(arguments[0])
	whenTrue := tsx.Unreparse(conditional.WhenTrue)
	return ast.IsIdentifier(argument) &&
		ast.IsIdentifier(whenTrue) &&
		argument.Text() == whenTrue.Text() &&
		configuredList(tsx.Unreparse(testCallee.Expression()), typeChecker)
}

func selectedPart(part *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsStringLiteralLike(part) {
		return true
	}
	if !ast.IsIdentifier(part) {
		return false
	}
	initializer := sharedmisc.ConstInitializer(part, typeChecker)
	if initializer != nil {
		return selectedValue(initializer, typeChecker)
	}
	// A mutable value may be normalized in the same straight-line block before use.
	owner := tsx.FindAncestor(part, ast.IsVariableStatement)
	if owner == nil || !ast.IsBlock(tsx.Parent(owner)) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(part)
	if symbol == nil {
		return false
	}
	target, _ := collections.WrittenBindings(tsx.Parent(owner), typeChecker).Reassigned.Get(symbol)
	var assignment *ast.Node
	if target != nil {
		assignment = tsx.Parent(target)
	}
	if assignment == nil || !ast.IsBinaryExpression(assignment) {
		return false
	}
	binary := assignment.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	statement := tsx.Parent(assignment)
	return ast.IsExpressionStatement(statement) &&
		tsx.Parent(statement) == tsx.Parent(owner) &&
		assignment.End() <= owner.Pos() &&
		selectedValue(tsx.Unreparse(binary.Right), typeChecker)
}

func importedLocale(value *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	if !ast.IsStringLiteralLike(tsx.Unreparse(binary.Right)) {
		return false
	}
	operator := binary.OperatorToken.Kind
	if operator != ast.KindBarBarToken && operator != ast.KindQuestionQuestionToken {
		return false
	}
	setting := tsx.Unreparse(binary.Left)
	// /^(?:language|locale)$/ on the member name.
	if !ast.IsPropertyAccessExpression(setting) ||
		(setting.Name().Text() != "language" && setting.Name().Text() != "locale") {
		return false
	}
	if coresyntaxast.ResolveImportedBinding(tsx.Unreparse(setting.Expression()), typeChecker, nil) == nil {
		return false
	}
	// Imported objects may expose a per-request getter. Require a finite set of
	// strings after the fallback, including when the module has no declarations.
	choices := collections.TypeParts(typeChecker.GetTypeAtLocation(value))
	if len(choices) == 0 {
		return false
	}
	for _, choice := range choices {
		if choice.Flags()&checker.TypeFlagsStringLiteral == 0 {
			return false
		}
	}
	return true
}

// A private helper can look request-keyed even when its only input is an imported
// language setting. Keep the normal warning if the function escapes or has a raw caller.
func configuredLocaleFormatter(key *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(key)
	if symbol == nil {
		return false
	}
	parameter := symbol.ValueDeclaration
	if parameter == nil || !ast.IsParameterDeclaration(parameter) || !ast.IsIdentifier(parameter.Name()) {
		return false
	}
	function := tsx.Parent(parameter)
	if !ast.IsFunctionDeclaration(function) ||
		function.Name() == nil ||
		function.Body() == nil ||
		!ast.IsSourceFile(tsx.Parent(function)) ||
		len(tsx.Parameters(function)) != 1 ||
		parameter.AsParameterDeclaration().DotDotDotToken != nil ||
		parameter.Initializer() != nil ||
		hasExportModifier(function) {
		return false
	}
	formatsLocale := false
	for _, reference := range coresyntaxast.ReferencesOf(parameter.Name(), function.Body(), typeChecker) {
		constructor := tsx.Parent(reference)
		if !ast.IsNewExpression(constructor) {
			continue
		}
		constructorArguments := tsx.Arguments(constructor)
		constructorCallee := tsx.Unreparse(constructor.Expression())
		if len(constructorArguments) > 0 && tsx.Unreparse(constructorArguments[0]) == reference &&
			ast.IsPropertyAccessExpression(constructorCallee) &&
			coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(constructorCallee.Expression()), "Intl", typeChecker) {
			formatsLocale = true
			break
		}
	}
	if !formatsLocale {
		return false
	}
	callers := coresyntaxast.ReferencesOf(function.Name(), tsx.Parent(function), typeChecker)
	if len(callers) == 0 || collections.WrittenBindings(function.Body(), typeChecker).Reassigned.Has(symbol) {
		return false
	}
	for _, reference := range callers {
		call := tsx.Parent(reference)
		if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != reference {
			return false
		}
		callArguments := tsx.Arguments(call)
		if len(callArguments) != 1 || !importedLocale(tsx.Unreparse(callArguments[0]), typeChecker) {
			return false
		}
	}
	return true
}

// hasExportModifier is `fn.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)`.
func hasExportModifier(function *ast.Node) bool {
	modifiers := function.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind == ast.KindExportKeyword {
			return true
		}
	}
	return false
}

// ConfiguredCacheKey is configuredCacheKey.
func ConfiguredCacheKey(key *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(key) {
		return false
	}
	initializer := sharedmisc.ConstInitializer(key, typeChecker)
	if initializer == nil {
		return configuredLocaleFormatter(key, typeChecker)
	}
	if !ast.IsTemplateExpression(initializer) {
		return false
	}
	for _, span := range initializer.AsTemplateExpression().TemplateSpans.Nodes {
		if !selectedPart(tsx.Unreparse(span.AsTemplateSpan().Expression), typeChecker) {
			return false
		}
	}
	return true
}
