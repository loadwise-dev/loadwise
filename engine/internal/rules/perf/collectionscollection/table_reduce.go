// Port of lib/performance/collections/table-reduce.ts.
package collectionscollection

import (
	"math"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A const string enum written as a table has the same finite key domain as an enum declaration.
func smallTable(literal, initializer *ast.Node) bool {
	if len(literal.Properties()) <= collections.ConstantTableLimit {
		return true
	}
	return collections.IsConstAssertion(initializer) && finiteStringEnum(literal)
}

func finiteStringEnum(literal *ast.Node) bool {
	if len(literal.Properties()) > collections.FiniteDomainLimit {
		return false
	}
	for _, entry := range literal.Properties() {
		if !ast.IsPropertyAssignment(entry) || !ast.IsIdentifier(entry.Name()) {
			return false
		}
		value := tsx.Unreparse(entry.Initializer())
		if !ast.IsStringLiteral(value) || entry.Name().Text() != value.Text() {
			return false
		}
	}
	return true
}

func localInitial(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(value) {
		return value
	}
	constant := collections.UnchangedConstant(value, typeChecker)
	if constant == nil || constant.Imported || collections.WrittenBindings(constant.Scope, typeChecker).Aliases.Has(value.Text()) {
		return nil
	}
	return ast.SkipOuterExpressions(constant.Binding.Initializer(), ast.OEKAll)
}

// Each entry is a literal field declaration table. Reject spreads that could add runtime keys.
func enumeratesFixedRow(source, declaration *ast.Node, typeChecker *checker.Checker) bool {
	argument := collections.EnumeratedArgument(source, typeChecker)
	list := declaration.AsVariableStatement().DeclarationList
	declarations := list.AsVariableDeclarationList().Declarations.Nodes
	if !coresyntaxast.HasBitFlag(list.Flags, ast.NodeFlagsConst) || len(declarations) != 1 || argument == nil || !ast.IsIdentifier(argument) {
		return false
	}
	if astkit.ValueDeclaration(argument, typeChecker) != declarations[0] {
		return false
	}
	row := tsx.Unreparse(declarations[0].Initializer())
	if row == nil || !ast.IsElementAccessExpression(row) {
		return false
	}
	table := tsx.Unreparse(row.Expression())
	return ast.IsIdentifier(table) && hasLiteralRows(table, typeChecker)
}

func hasLiteralRows(name *ast.Node, typeChecker *checker.Checker) bool {
	constant := collections.UnchangedConstant(name, typeChecker)
	if constant == nil {
		return false
	}
	table := ast.SkipOuterExpressions(constant.Binding.Initializer(), ast.OEKAll)
	if !ast.IsObjectLiteralExpression(table) || len(table.Properties()) > collections.FiniteDomainLimit {
		return false
	}
	for _, entry := range table.Properties() {
		if !ast.IsPropertyAssignment(entry) {
			return false
		}
		row := tsx.Unreparse(entry.Initializer())
		if !ast.IsObjectLiteralExpression(row) || len(row.Properties()) > collections.FiniteDomainLimit || slices.ContainsFunc(row.Properties(), ast.IsSpreadAssignment) {
			return false
		}
	}
	return true
}

// Follow a destructured list parameter only through a private helper's sole call.
func listArgument(input *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := sharedmisc.SymbolOf(input, typeChecker)
	if symbol == nil {
		return nil
	}
	binding := symbol.ValueDeclaration
	if binding == nil || !ast.IsBindingElement(binding) || binding.Initializer() != nil || binding.AsBindingElement().DotDotDotToken != nil {
		return nil
	}
	pattern := tsx.Parent(binding)
	if !ast.IsObjectBindingPattern(pattern) || !ast.IsParameterDeclaration(tsx.Parent(pattern)) {
		return nil
	}
	owner := tsx.Parent(tsx.Parent(pattern))
	if !ast.IsArrowFunction(owner) || len(tsx.Parameters(owner)) != 1 || !ast.IsVariableDeclaration(tsx.Parent(owner)) {
		return nil
	}
	name := tsx.Parent(owner).Name()
	if !ast.IsIdentifier(name) || sharedmisc.ConstInitializer(name, typeChecker) != owner || ast.GetCombinedModifierFlags(tsx.Parent(owner)) != 0 {
		return nil
	}
	if exportedByName(name, typeChecker) {
		return nil
	}
	if !ast.IsExternalModule(ast.GetSourceFileOfNode(input)) || len(coresyntaxast.ReferencesOf(input, tsx.Unreparse(owner.Body()), typeChecker)) != 0 {
		return nil
	}
	return selectedArgument(name, binding, typeChecker)
}

func exportedByName(name *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(name)
	for _, statement := range tsx.Statements(ast.GetSourceFileOfNode(name).AsNode()) {
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		clause := statement.AsExportDeclaration().ExportClause
		if clause == nil || !ast.IsNamedExports(clause) {
			continue
		}
		for _, entry := range clause.Elements() {
			local := entry.AsExportSpecifier().PropertyName
			if local == nil {
				local = entry.Name()
			}
			if ast.IsIdentifier(local) && collections.ResolvedSymbol(local, typeChecker) == symbol {
				return true
			}
		}
	}
	return false
}

func selectedArgument(name, binding *ast.Node, typeChecker *checker.Checker) *ast.Node {
	calls := coresyntaxast.ReferencesOf(name, ast.GetSourceFileOfNode(name).AsNode(), typeChecker)
	if len(calls) != 1 {
		return nil
	}
	call := tsx.Parent(calls[0])
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != calls[0] || len(tsx.Arguments(call)) == 0 {
		return nil
	}
	options := tsx.Unreparse(tsx.Arguments(call)[0])
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	key := binding.AsBindingElement().PropertyName
	if key == nil {
		key = binding.Name()
	}
	if !ast.IsIdentifier(key) {
		return nil
	}
	var property *ast.Node
	for _, entry := range options.Properties() {
		if entry.Name() == nil || !ast.IsIdentifier(entry.Name()) {
			return nil
		}
		if entry.Name().Text() == key.Text() {
			if property != nil {
				return nil
			}
			property = entry
		}
	}
	if property == nil {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	return nil
}

func singleLiteralEntry(expression *ast.Node) bool {
	return ast.IsArrayLiteralExpression(expression) && len(expression.Elements()) <= 1 && !slices.ContainsFunc(expression.Elements(), ast.IsSpreadElement)
}

// A map or a flatMap returning one literal entry cannot widen a filtered field list.
func preservesCount(output *ast.Node, typeChecker *checker.Checker) bool {
	if arrayMethod(output, "map", typeChecker) {
		return true
	}
	if !arrayMethod(output, "flatMap", typeChecker) {
		return false
	}
	callback := configurationCallback(output)
	if callback == nil {
		return false
	}
	body := tsx.Unreparse(callback.Body())
	if body == nil {
		return false
	}
	if ast.IsArrayLiteralExpression(body) {
		return singleLiteralEntry(body)
	}
	if !ast.IsBlock(body) {
		return false
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 {
		return false
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil || !ast.IsArrayLiteralExpression(tsx.Unreparse(last.Expression())) {
		return false
	}
	for _, statement := range statements[:len(statements)-1] {
		if !ast.IsVariableStatement(statement) {
			return false
		}
	}
	return singleLiteralEntry(tsx.Unreparse(last.Expression()))
}

func projectedLiteralRows(input *ast.Node, typeChecker *checker.Checker) bool {
	argument := listArgument(input, typeChecker)
	if argument == nil || !ast.IsIdentifier(argument) {
		return false
	}
	symbol := sharedmisc.SymbolOf(argument, typeChecker)
	if symbol == nil {
		return false
	}
	binding := symbol.ValueDeclaration
	if binding == nil || !ast.IsVariableDeclaration(binding) || !ast.IsIdentifier(binding.Name()) {
		return false
	}
	uses := coresyntaxast.ReferencesOf(binding.Name(), ast.GetSourceFileOfNode(binding).AsNode(), typeChecker)
	for _, use := range uses {
		parent := tsx.Parent(use)
		if use != argument && (!ast.IsPropertyAccessExpression(parent) || parent.Name().Text() != "length") {
			return false
		}
	}
	list := sharedmisc.ConstInitializer(argument, typeChecker)
	if list == nil || !preservesCount(list, typeChecker) {
		return false
	}
	return filteredRowValues(tableMethodReceiver(list), typeChecker)
}

func filteredRowValues(filtered *ast.Node, typeChecker *checker.Checker) bool {
	if !arrayMethod(filtered, "filter", typeChecker) {
		return false
	}
	source := tableMethodReceiver(filtered)
	if ast.IsIdentifier(source) {
		constant := collections.UnchangedConstant(source, typeChecker)
		if constant == nil || !ast.IsIdentifier(constant.Binding.Name()) || constant.Imported {
			return false
		}
		if len(coresyntaxast.ReferencesOf(constant.Binding.Name(), constant.Scope, typeChecker)) != 1 {
			return false
		}
		source = tsx.Unreparse(constant.Binding.Initializer())
	}
	row := collections.EnumeratedArgument(ast.SkipOuterExpressions(source, ast.OEKAll), typeChecker)
	if row == nil || !ast.IsElementAccessExpression(row) {
		return false
	}
	name := tsx.Unreparse(row.Expression())
	if !ast.IsIdentifier(name) {
		return false
	}
	table := collections.UnchangedConstant(name, typeChecker)
	// A third module can extend imported or exported rows before this enumeration.
	if table == nil || table.Imported || ast.GetCombinedModifierFlags(table.Binding) != 0 || exportedByName(name, typeChecker) {
		return false
	}
	return onlyRegistryRead(name, typeChecker) && hasLiteralRows(name, typeChecker)
}

func arrayMethod(value *ast.Node, name string, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(value) {
		return false
	}
	member := tsx.Unreparse(value.Expression())
	return ast.IsPropertyAccessExpression(member) && member.Name().Text() == name && collections.IsStandardArrayCall(value, typeChecker)
}

func tableMethodReceiver(call *ast.Node) *ast.Node {
	return tsx.Unreparse(tsx.Unreparse(call.Expression()).Expression())
}

func selectsFields(call *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) {
		return false
	}
	constant := collections.UnchangedConstant(tsx.Unreparse(call.Expression()), typeChecker)
	if constant == nil {
		return false
	}
	factory := tsx.Unreparse(constant.Binding.Initializer())
	if factory == nil || !ast.IsArrowFunction(factory) || !ast.IsBlock(tsx.Unreparse(factory.Body())) {
		return false
	}
	statements := tsx.Statements(tsx.Unreparse(factory.Body()))
	if len(statements) != 2 || !ast.IsVariableStatement(statements[0]) || !ast.IsReturnStatement(statements[1]) || statements[1].Expression() == nil {
		return false
	}
	return projectsAtMostOne(tsx.Unreparse(statements[1].Expression()), statements[0], typeChecker)
}

func projectsAtMostOne(output, declaration *ast.Node, typeChecker *checker.Checker) bool {
	if arrayMethod(output, "map", typeChecker) {
		filtered := tableMethodReceiver(output)
		return arrayMethod(filtered, "filter", typeChecker) && enumeratesFixedRow(ast.SkipOuterExpressions(tableMethodReceiver(filtered), ast.OEKAll), declaration, typeChecker)
	}
	if !arrayMethod(output, "flatMap", typeChecker) {
		return false
	}
	callback := configurationCallback(output)
	if callback == nil || !ast.IsConditionalExpression(tsx.Unreparse(callback.Body())) {
		return false
	}
	conditional := tsx.Unreparse(callback.Body()).AsConditionalExpression()
	return singleLiteralEntry(tsx.Unreparse(conditional.WhenTrue)) && singleLiteralEntry(tsx.Unreparse(conditional.WhenFalse)) && enumeratesFixedRow(tableMethodReceiver(output), declaration, typeChecker)
}

// An exported list could be extended through another indexed read, e.g. table[key].push(...rows).
func onlyRegistryRead(name *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(name)
	var anotherRead func(*ast.Node) bool
	anotherRead = func(node *ast.Node) bool {
		if ast.IsImportDeclaration(node) {
			return false
		}
		if ast.IsIdentifier(node) && node != name && (symbol == nil || tsx.Parent(node) != symbol.ValueDeclaration) && node.Text() == name.Text() && typeChecker.GetSymbolAtLocation(node) == symbol {
			return true
		}
		return tsx.ForEachChildUntil(node, anotherRead)
	}
	return !anotherRead(ast.GetSourceFileOfNode(name).AsNode())
}

// A registry can precompute one field list per row, explicitly or by reducing over an enum.
func selectsDeclaredFields(input *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(input) && projectedLiteralRows(input, typeChecker) {
		return true
	}
	lookup := localInitial(input, typeChecker)
	if lookup == nil || !ast.IsElementAccessExpression(lookup) {
		return false
	}
	name := tsx.Unreparse(lookup.Expression())
	if !ast.IsIdentifier(name) {
		return false
	}
	registry := collections.UnchangedConstant(name, typeChecker)
	if registry == nil || !registry.Imported || !onlyRegistryRead(name, typeChecker) {
		return false
	}
	table := ast.SkipOuterExpressions(registry.Binding.Initializer(), ast.OEKAll)
	if ast.IsObjectLiteralExpression(table) {
		if len(table.Properties()) == 0 || len(table.Properties()) > collections.FiniteDomainLimit {
			return false
		}
		for _, entry := range table.Properties() {
			if !ast.IsPropertyAssignment(entry) || !selectsFields(tsx.Unreparse(entry.Initializer()), typeChecker) {
				return false
			}
		}
		return true
	}
	return precomputesLists(table, typeChecker)
}

func precomputesLists(table *ast.Node, typeChecker *checker.Checker) bool {
	if !arrayMethod(table, "reduce", typeChecker) || !enumeratesConstantTable(tableMethodReceiver(table), typeChecker) {
		return false
	}
	arguments := tsx.Arguments(table)
	if len(arguments) < 2 {
		return false
	}
	seed := ast.SkipOuterExpressions(arguments[1], ast.OEKAll)
	if !ast.IsObjectLiteralExpression(seed) || len(seed.Properties()) != 0 {
		return false
	}
	callback := configurationCallback(table)
	if callback == nil || len(tsx.Parameters(callback)) == 0 || ast.IsBlock(callback.Body()) {
		return false
	}
	accumulator := tsx.Parameters(callback)[0]
	body := tsx.Unreparse(callback.Body())
	if collections.MayChange(typeChecker.GetSymbolAtLocation(accumulator.Name()), body, typeChecker) {
		return false
	}
	result := ast.SkipOuterExpressions(body, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(result) || len(result.Properties()) != 2 {
		return false
	}
	spread, field := result.Properties()[0], result.Properties()[1]
	if !ast.IsSpreadAssignment(spread) {
		return false
	}
	expression := tsx.Unreparse(spread.Expression())
	return ast.IsIdentifier(expression) && astkit.ValueDeclaration(expression, typeChecker) == accumulator && ast.IsPropertyAssignment(field) && selectsFields(tsx.Unreparse(field.Initializer()), typeChecker)
}

func enumeratesConstantTable(input *ast.Node, typeChecker *checker.Checker) bool {
	argument := collections.EnumeratedArgument(input, typeChecker)
	if argument == nil {
		return false
	}
	identifier := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if !ast.IsIdentifier(identifier) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	declarationSymbol := collections.ResolvedSymbol(identifier, typeChecker)
	if declarationSymbol == nil {
		return false
	}
	binding := declarationSymbol.ValueDeclaration
	if binding == nil || !ast.IsVariableDeclaration(binding) || binding.Initializer() == nil || !coresyntaxast.HasBitFlag(tsx.Parent(binding).Flags, ast.NodeFlagsConst) {
		return false
	}
	initializer := tsx.Unreparse(binding.Initializer())
	literal := ast.SkipOuterExpressions(initializer, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(literal) || !smallTable(literal, initializer) || slices.ContainsFunc(literal.Properties(), ast.IsSpreadAssignment) {
		return false
	}
	declaringScope := tsx.FindAncestor(binding, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
	if declaringScope == nil {
		return false
	}
	declaringFile := ast.GetSourceFileOfNode(declaringScope)
	inputFile := ast.GetSourceFileOfNode(input).AsNode()
	inSameFile := declaringFile.AsNode() == inputFile
	usePosition := math.MaxInt
	if inSameFile {
		usePosition = input.Pos()
	}
	return !collections.WrittenBindings(declaringScope, typeChecker).Aliases.Has(tsx.Text(declaringFile, binding.Name())) &&
		(inSameFile || !collections.WrittenBindings(inputFile, typeChecker).Aliases.Has(identifier.Text())) &&
		!collections.MayChangeBefore(declarationSymbol, declaringScope, usePosition, typeChecker) &&
		!collections.MayChangeBefore(symbol, inputFile, input.Pos(), typeChecker)
}
