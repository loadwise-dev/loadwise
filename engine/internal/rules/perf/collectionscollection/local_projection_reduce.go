// Port of lib/performance/collections/local-projection-reduce.ts.
package collectionscollection

import (
	"math"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func literalWidth(expression *ast.Node, depth int) float64 {
	object := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(object) || depth > collections.MaxBoundDepth {
		return math.Inf(1)
	}
	width := 0.0
	for _, field := range object.Properties() {
		switch {
		case ast.IsSpreadAssignment(field):
			spread := ast.SkipOuterExpressions(field.Expression(), ast.OEKAll)
			if ast.IsBinaryExpression(spread) && spread.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
				spread = spread.AsBinaryExpression().Right
			}
			width += literalWidth(spread, depth+1)
		case ast.IsShorthandPropertyAssignment(field), ast.IsPropertyAssignment(field) && !ast.IsComputedPropertyName(field.Name()):
			width++
		default:
			return math.Inf(1)
		}
	}
	return width
}

func references(name *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	binding := sharedmisc.SymbolOf(name, typeChecker)
	candidates, _ := sharedmisc.IdentifiersByName(ast.GetSourceFileOfNode(name).AsNode()).Get(name.Text())
	var uses []*ast.Node
	for _, candidate := range candidates {
		if candidate != name && (sharedmisc.SymbolOf(candidate, typeChecker) == binding ||
			(ast.IsExportSpecifier(tsx.Parent(candidate)) && collections.ResolvedSymbol(candidate, typeChecker) == binding)) {
			uses = append(uses, candidate)
		}
	}
	return uses
}

// Passing a table to another local function is safe here only if it indexes the
// parameter and reads the result without adding fields or passing the row on.
func readsRow(use *ast.Node, typeChecker *checker.Checker) bool {
	call := tsx.Parent(use)
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) || slices.ContainsFunc(tsx.Arguments(call), ast.IsSpreadElement) {
		return false
	}
	owner := sharedmisc.ConstInitializer(tsx.Unreparse(call.Expression()), typeChecker)
	if owner == nil || !ast.IsArrowFunction(owner) {
		return false
	}
	index := slices.IndexFunc(tsx.Arguments(call), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == use })
	parameters := tsx.Parameters(owner)
	if index < 0 || index >= len(parameters) {
		return false
	}
	parameter := parameters[index]
	if !ast.IsIdentifier(parameter.Name()) || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	for _, reference := range references(parameter.Name(), typeChecker) {
		read := tsx.Parent(reference)
		if !ast.IsElementAccessExpression(read) || tsx.Unreparse(read.Expression()) != reference {
			return false
		}
		row := tsx.Parent(read)
		if !ast.IsVariableDeclaration(row) || !ast.IsIdentifier(row.Name()) {
			return false
		}
		for _, field := range references(row.Name(), typeChecker) {
			access := tsx.Parent(field)
			if !ast.IsElementAccessExpression(access) || tsx.Unreparse(access.Expression()) != field || !ast.IsVariableDeclaration(tsx.Parent(access)) {
				return false
			}
		}
	}
	return true
}

func projectsAnotherRow(use, caller *ast.Node, index int, typeChecker *checker.Checker) bool {
	read := tsx.Parent(use)
	if !ast.IsElementAccessExpression(read) || tsx.Unreparse(read.Expression()) != use {
		return false
	}
	argument := read
	if parent := tsx.Parent(read); ast.IsSpreadAssignment(parent) {
		argument = tsx.Parent(parent)
	}
	other := tsx.Parent(argument)
	return ast.IsCallExpression(other) && ast.IsIdentifier(tsx.Unreparse(other.Expression())) &&
		index >= 0 && index < len(tsx.Arguments(other)) && tsx.Unreparse(tsx.Arguments(other)[index]) == argument &&
		typeChecker.GetSymbolAtLocation(tsx.Unreparse(other.Expression())) == typeChecker.GetSymbolAtLocation(tsx.Unreparse(caller.Expression()))
}

func fixedRegistry(name, caller *ast.Node, typeChecker *checker.Checker) *ast.Node {
	source := collections.UnchangedConstant(name, typeChecker)
	// Other importers can mutate a shared row even when its declaration uses "as const".
	if source == nil || source.Imported || ast.GetCombinedModifierFlags(source.Binding) != 0 {
		return nil
	}
	literal := ast.SkipOuterExpressions(source.Binding.Initializer(), ast.OEKAll)
	if !ast.IsObjectLiteralExpression(literal) || len(literal.Properties()) == 0 {
		return nil
	}
	writes := collections.WrittenBindings(source.Scope, typeChecker)
	if writes.Aliases.Has(name.Text()) || writes.Mutated.Has(typeChecker.GetSymbolAtLocation(name)) {
		return nil
	}
	index := slices.IndexFunc(tsx.Arguments(caller), func(argument *ast.Node) bool {
		argument = tsx.Unreparse(argument)
		return argument.Pos() <= name.Pos() && argument.End() >= name.End()
	})
	for _, use := range references(name, typeChecker) {
		if use == source.Binding.Name() || projectsAnotherRow(use, caller, index, typeChecker) {
			continue
		}
		if !readsRow(use, typeChecker) {
			return nil
		}
	}
	return literal
}

func rowLookup(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	row := value
	if ast.IsIdentifier(row) {
		binding := collections.UnchangedConstant(row, typeChecker)
		if binding == nil || binding.Imported || collections.MayChange(typeChecker.GetSymbolAtLocation(row), binding.Scope, typeChecker) {
			return nil
		}
		for _, other := range references(row, typeChecker) {
			if other != binding.Binding.Name() {
				return nil
			}
		}
		row = ast.SkipOuterExpressions(binding.Binding.Initializer(), ast.OEKAll)
		if ast.IsConditionalExpression(row) {
			alternate := tsx.Unreparse(row.AsConditionalExpression().WhenFalse)
			if ast.IsIdentifier(alternate) && alternate.Text() == "undefined" {
				row = tsx.Unreparse(row.AsConditionalExpression().WhenTrue)
			}
		}
	}
	return row
}

func declaredRowWidth(value, caller *ast.Node, typeChecker *checker.Checker) float64 {
	var member *ast.Node
	if ast.IsPropertyAccessExpression(value) {
		member = value
		value = tsx.Unreparse(member.Expression())
	}
	row := rowLookup(value, typeChecker)
	if row == nil || !ast.IsElementAccessExpression(row) || !ast.IsIdentifier(tsx.Unreparse(row.Expression())) {
		return math.Inf(1)
	}
	registry := fixedRegistry(tsx.Unreparse(row.Expression()), caller, typeChecker)
	if registry == nil {
		return math.Inf(1)
	}
	width := 0.0
	for _, entry := range registry.Properties() {
		if !ast.IsPropertyAssignment(entry) || !ast.IsObjectLiteralExpression(tsx.Unreparse(entry.Initializer())) {
			return math.Inf(1)
		}
		fields := tsx.Unreparse(entry.Initializer())
		if member == nil {
			width = math.Max(width, literalWidth(fields, 0))
			continue
		}
		if literalWidth(fields, 0) > collections.FiniteDomainLimit {
			return math.Inf(1)
		}
		index := slices.IndexFunc(fields.Properties(), func(field *ast.Node) bool {
			return field.Name() != nil && ast.IsIdentifier(field.Name()) && field.Name().Text() == member.Name().Text()
		})
		if index < 0 || !ast.IsPropertyAssignment(fields.Properties()[index]) {
			return math.Inf(1)
		}
		width = math.Max(width, literalWidth(fields.Properties()[index].Initializer(), 0))
	}
	return width
}

func fixedRowArgument(value *ast.Node, typeChecker *checker.Checker) bool {
	caller := tsx.Parent(value)
	if !ast.IsCallExpression(caller) {
		return false
	}
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken {
		return literalWidth(value.AsBinaryExpression().Right, 0) <= collections.FiniteDomainLimit &&
			declaredRowWidth(tsx.Unreparse(value.AsBinaryExpression().Left), caller, typeChecker) <= collections.FiniteDomainLimit
	}
	if ast.IsObjectLiteralExpression(value) {
		fields := value.Properties()
		if len(fields) == 0 || !ast.IsSpreadAssignment(fields[0]) {
			return false
		}
		for _, field := range fields[1:] {
			if !ast.IsPropertyAssignment(field) {
				return false
			}
		}
		return float64(len(fields)-1)+declaredRowWidth(tsx.Unreparse(fields[0].Expression()), caller, typeChecker) <= collections.FiniteDomainLimit
	}
	return declaredRowWidth(value, caller, typeChecker) <= collections.FiniteDomainLimit
}

// A nil value with ok means a read, not an assignment.
func checkedFieldUse(use *ast.Node, key string) (value *ast.Node, ok bool) {
	access := tsx.Parent(use)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != use || access.Name().Text() == "__proto__" {
		return nil, false
	}
	parent := tsx.Parent(access)
	if ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == access {
		return nil, false
	}
	if ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Left) == access && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		if key == "" || access.Name().Text() == key {
			return tsx.Unreparse(parent.AsBinaryExpression().Right), true
		}
		return nil, true
	}
	// For a nested options object, permit a presence check but no aliases or deeper writes.
	if key == access.Name().Text() && !ast.IsIfStatement(parent) {
		return nil, false
	}
	return nil, true
}

// Follow local options assembled with named assignments. A computed write or an
// escape leaves the key set open, even if the initializer was a literal.
func fixedArgument(argument *ast.Node, typeChecker *checker.Checker) bool {
	member := ast.IsPropertyAccessExpression(argument)
	root := argument
	key := ""
	if member {
		root = tsx.Unreparse(argument.Expression())
		key = argument.Name().Text()
	}
	if !ast.IsIdentifier(root) {
		return literalWidth(argument, 0) <= collections.FiniteDomainLimit
	}
	initializer := sharedmisc.ConstInitializer(root, typeChecker)
	if initializer == nil || !ast.IsObjectLiteralExpression(initializer) || !ast.IsVariableDeclaration(tsx.Parent(initializer)) {
		return false
	}
	scope := tsx.FindAncestor(initializer, ast.IsFunctionLike)
	if scope == nil || scope != tsx.FindAncestor(root, ast.IsFunctionLike) || tsx.FindAncestor(root, func(node *ast.Node) bool { return ast.IsIterationStatement(node, false) }) != nil {
		return false
	}
	width := literalWidth(initializer, 0)
	if width > collections.FiniteDomainLimit {
		return false
	}
	if member {
		for _, field := range initializer.Properties() {
			if field.Name() == nil || !ast.IsIdentifier(field.Name()) || field.Name().Text() == key {
				return false
			}
		}
	}
	assigned := !member
	for _, use := range references(root, typeChecker) {
		if use == tsx.Parent(initializer).Name() {
			continue
		}
		if tsx.FindAncestor(use, ast.IsFunctionLike) != scope {
			return false
		}
		if use.Pos() > root.Pos() {
			continue
		}
		value, ok := checkedFieldUse(use, key)
		if !ok {
			return false
		}
		if value == nil || value == tsx.Parent(argument) {
			continue
		}
		if !member {
			width++
			continue
		}
		if literalWidth(value, 0) > collections.FiniteDomainLimit {
			return false
		}
		assigned = true
	}
	return assigned && width <= collections.FiniteDomainLimit
}

func directEnumeration(input *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if ast.IsCallExpression(input) {
		callee := tsx.Unreparse(input.Expression())
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "filter" && collections.IsStandardArrayCall(input, typeChecker) {
			return collections.EnumeratedArgument(tsx.Unreparse(callee.Expression()), typeChecker)
		}
	}
	return collections.EnumeratedArgument(input, typeChecker)
}

func localProjectionReason(input *ast.Node, typeChecker *checker.Checker) string {
	argument := directEnumeration(input, typeChecker)
	if argument == nil || !ast.IsIdentifier(argument) {
		return ""
	}
	symbol := sharedmisc.SymbolOf(argument, typeChecker)
	if symbol == nil {
		return ""
	}
	parameter := symbol.ValueDeclaration
	if parameter == nil || !ast.IsParameterDeclaration(parameter) || parameter.AsParameterDeclaration().DotDotDotToken != nil || parameter.Initializer() != nil {
		return ""
	}
	owner := tsx.Parent(parameter)
	declaration := tsx.Parent(owner)
	if !ast.IsArrowFunction(owner) || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return ""
	}
	name := declaration.Name()
	statement := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsExternalModule(ast.GetSourceFileOfNode(name)) {
		return ""
	}
	if !ast.IsVariableStatement(statement) || (statement.Modifiers() != nil && len(statement.Modifiers().Nodes) > 0) || sharedmisc.ConstInitializer(name, typeChecker) != owner {
		return ""
	}
	uses := slices.DeleteFunc(references(argument, typeChecker), func(use *ast.Node) bool { return use == parameter.Name() })
	if tsx.FindAncestor(argument, ast.IsFunctionLike) != owner ||
		tsx.FindAncestor(argument, func(node *ast.Node) bool { return ast.IsIterationStatement(node, false) }) != nil ||
		slices.ContainsFunc(uses, func(use *ast.Node) bool { return use.Pos() < argument.Pos() }) {
		return ""
	}
	index := slices.Index(tsx.Parameters(owner), parameter)
	callers := references(name, typeChecker)
	if len(callers) == 0 {
		return ""
	}
	for _, use := range callers {
		call := tsx.Parent(use)
		if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != use || slices.ContainsFunc(tsx.Arguments(call), ast.IsSpreadElement) {
			return ""
		}
		// A borrowed row may be enumerated again after this call. Even a later
		// write or escape through the parameter invalidates its literal width.
		if index < 0 || index >= len(tsx.Arguments(call)) {
			return ""
		}
		value := tsx.Unreparse(tsx.Arguments(call)[index])
		if fixedArgument(value, typeChecker) {
			continue
		}
		if !ast.IsObjectLiteralExpression(value) && len(uses) > 0 {
			return ""
		}
		if !fixedRowArgument(value, typeChecker) {
			return ""
		}
	}
	return "This local helper enumerates only fixed fields supplied by its callers. Review if it starts accepting arbitrary records."
}
