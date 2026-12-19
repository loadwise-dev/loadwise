// Port of lib/accessibility/frame-spread-shape.ts.
package corerules

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// frameGuard is `FrameGuard`.
type frameGuard struct {
	path   []string
	truthy bool
}

var iframePresentationProps = map[string]bool{
	"title":                   true,
	"aria-label":              true,
	"aria-labelledby":         true,
	"aria-hidden":             true,
	"hidden":                  true,
	"style":                   true,
	"inert":                   true,
	"popover":                 true,
	"dangerouslysetinnerhtml": true,
}

var zodPackageFile = jsre.MustCompile(`[/\\]node_modules[/\\]zod[/\\]`, "")

// skipOuter is ts.skipOuterExpressions(node).
func skipOuter(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// propertyName: ok is false where the TypeScript returns undefined.
func propertyName(node *ast.Node) (name string, ok bool) {
	if node != nil && (ast.IsIdentifier(node) || ast.IsStringLiteral(node)) {
		return node.Text(), true
	}
	return "", false
}

// closedFields returns nil where the TypeScript returns undefined; the fields keep their source order.
func closedFields(object *ast.Node) *jskit.Map[string, *ast.Node] {
	fields := jskit.NewMap[string, *ast.Node]()
	for _, member := range object.Properties() {
		if !ast.IsPropertyAssignment(member) && !ast.IsShorthandPropertyAssignment(member) {
			return nil
		}
		key, named := propertyName(member.Name())
		if !named || key == "__proto__" || fields.Has(key) {
			return nil
		}
		if ast.IsPropertyAssignment(member) {
			fields.Set(key, tsx.Unreparse(member.Initializer()))
		} else {
			fields.Set(key, member.Name())
		}
	}
	return fields
}

func standardZodImport(receiver *ast.Node, typeChecker *checker.Checker) bool {
	imported := securitybindings.ImportedFrom(receiver, typeChecker)
	if imported == nil || imported.Module != "zod" || !exportedIs(imported.Exported, "z") {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	if symbol == nil || !coresyntaxast.HasBitFlag(symbol.Flags, ast.SymbolFlagsAlias) {
		return false
	}
	resolved := typeChecker.GetAliasedSymbol(symbol).ValueDeclaration
	return resolved == nil || zodPackageFile.Test(ast.GetSourceFileOfNode(resolved).FileName())
}

// schemaMethod returns the sole argument of the `name` call, or nil where the TypeScript returns undefined.
func schemaMethod(expression *ast.Node, name string, typeChecker *checker.Checker) *ast.Node {
	if expression == nil || !ast.IsCallExpression(expression) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(expression.Expression())) ||
		tsx.Unreparse(expression.Expression()).Name().Text() != name {
		return nil
	}
	if !standardZodImport(tsx.Unreparse(tsx.Unreparse(expression.Expression()).Expression()), typeChecker) {
		return nil
	}
	arguments := tsx.Arguments(expression)
	if len(arguments) == 1 {
		return arguments[0]
	}
	return nil
}

func withoutOptional(schema *ast.Node) *ast.Node {
	if ast.IsCallExpression(schema) &&
		len(tsx.Arguments(schema)) == 0 &&
		ast.IsPropertyAccessExpression(tsx.Unreparse(schema.Expression())) &&
		tsx.Unreparse(schema.Expression()).Name().Text() == "optional" {
		return tsx.Unreparse(tsx.Unreparse(schema.Expression()).Expression())
	}
	return schema
}

func knownStringSchema(schema *ast.Node, typeChecker *checker.Checker) bool {
	call := withoutOptional(schema)
	return ast.IsCallExpression(call) &&
		len(tsx.Arguments(call)) == 0 &&
		ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) &&
		tsx.Unreparse(call.Expression()).Name().Text() == "string" &&
		standardZodImport(tsx.Unreparse(tsx.Unreparse(call.Expression()).Expression()), typeChecker)
}

func schemaField(schema *ast.Node, name string, typeChecker *checker.Checker) *ast.Node {
	object := schemaMethod(schema, "object", typeChecker)
	var fields *jskit.Map[string, *ast.Node]
	if object != nil && ast.IsObjectLiteralExpression(object) {
		fields = closedFields(object)
	}
	if fields == nil {
		return nil
	}
	for _, key := range fields.Keys() {
		field, _ := fields.Get(key)
		if key != name && !knownStringSchema(field, typeChecker) {
			return nil
		}
	}
	field, _ := fields.Get(name)
	return field
}

func listElementSchema(schema *ast.Node, typeChecker *checker.Checker) *ast.Node {
	array := schemaMethod(withoutOptional(schema), "array", typeChecker)
	var alternatives *ast.Node
	if array != nil {
		alternatives = schemaMethod(array, "union", typeChecker)
	}
	if alternatives == nil || !ast.IsArrayLiteralExpression(alternatives) || len(alternatives.Elements()) != 2 {
		return nil
	}
	text, object := alternatives.Elements()[0], alternatives.Elements()[1]
	if withoutOptional(text) == text && knownStringSchema(text, typeChecker) {
		return object
	}
	return nil
}

func declarationAt(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var binding *ast.Symbol
	if ast.IsIdentifier(node) && ast.IsShorthandPropertyAssignment(tsx.Parent(node)) {
		binding = typeChecker.GetShorthandAssignmentValueSymbol(tsx.Parent(node))
	} else {
		binding = typeChecker.GetSymbolAtLocation(node)
	}
	return declarationOfSymbol(binding)
}

func invocationDeclaration(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(call)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	return declarationOfSymbol(symbol)
}

func isIdentifierUse(candidate *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	return candidate != nil && ast.IsIdentifier(candidate) && declarationAt(candidate, typeChecker) == declaration
}

// firstArgument is `call.arguments[0]`, nil where the TypeScript has undefined.
func firstArgument(call *ast.Node) *ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	return arguments[0]
}

func isStringResult(expression *ast.Node, input *ast.Node, typeChecker *checker.Checker) bool {
	if expression == nil {
		return false
	}
	result := skipOuter(expression)
	if ast.IsStringLiteralLike(result) || ast.IsTemplateExpression(result) || isIdentifierUse(result, input, typeChecker) {
		return true
	}
	if !ast.IsCallExpression(result) || !isIdentifierUse(firstArgument(result), input, typeChecker) {
		return false
	}
	helper := invocationDeclaration(tsx.Unreparse(result.Expression()), typeChecker)
	if helper == nil || !ast.IsFunctionDeclaration(helper) || helper.Body() == nil || helper.BodyData().AsteriskToken != nil {
		return false
	}
	if ast.HasSyntacticModifier(helper, ast.ModifierFlagsAsync) {
		return false
	}
	parameters := tsx.Parameters(helper)
	if len(parameters) == 0 {
		return false
	}
	parameter := parameters[0]
	if !ast.IsIdentifier(parameter.Name()) || parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	statements := tsx.Statements(helper.Body())
	if len(statements) == 0 {
		return false
	}
	returned := statements[len(statements)-1]
	if !ast.IsReturnStatement(returned) || returned.Expression() == nil {
		return false
	}
	returnedExpression := tsx.Unreparse(returned.Expression())
	if len(statements) == 1 {
		return isIdentifierUse(returnedExpression, parameter, typeChecker) ||
			ast.IsStringLiteralLike(returnedExpression) ||
			ast.IsTemplateExpression(returnedExpression)
	}
	if len(statements) != 4 {
		return false
	}
	setup, initialize, guard := statements[0], statements[1], statements[2]
	if !ast.IsVariableStatement(setup) ||
		!ast.IsVariableStatement(initialize) ||
		len(initialize.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
		!ast.IsIfStatement(guard) ||
		guard.AsIfStatement().ElseStatement != nil ||
		!ast.IsBlock(guard.AsIfStatement().ThenStatement) ||
		len(tsx.Statements(guard.AsIfStatement().ThenStatement)) != 1 {
		return false
	}
	alias := initialize.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
	assign := tsx.Statements(guard.AsIfStatement().ThenStatement)[0]
	if !isIdentifierUse(tsx.Unreparse(alias.Initializer()), parameter, typeChecker) ||
		!isIdentifierUse(returnedExpression, alias, typeChecker) ||
		!ast.IsExpressionStatement(assign) ||
		!ast.IsBinaryExpression(tsx.Unreparse(assign.Expression())) ||
		tsx.Unreparse(assign.Expression()).AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
		!isIdentifierUse(tsx.Unreparse(tsx.Unreparse(assign.Expression()).AsBinaryExpression().Left), alias, typeChecker) ||
		!ast.IsTemplateExpression(tsx.Unreparse(tsx.Unreparse(assign.Expression()).AsBinaryExpression().Right)) {
		return false
	}
	assignmentTarget := tsx.Unreparse(tsx.Unreparse(assign.Expression()).AsBinaryExpression().Left)
	safe := true
	relmisc.WalkNodes(helper.Body(), func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) || !ast.IsAssignmentTarget(node) || node == assignmentTarget {
			return false
		}
		binding := declarationAt(node, typeChecker)
		if binding == parameter || binding == alias {
			safe = false
			return true
		}
		return false
	}, nil)
	return safe
}

func isStringBranchMap(callback *ast.Node, typeChecker *checker.Checker) bool {
	if callback == nil || !ast.IsArrowFunction(callback) || !ast.IsBlock(callback.Body()) ||
		len(tsx.Parameters(callback)) != 1 || ast.HasSyntacticModifier(callback, ast.ModifierFlagsAsync) {
		return false
	}
	item := tsx.Parameters(callback)[0]
	statements := tsx.Statements(callback.Body())
	if len(statements) != 2 {
		return false
	}
	guard, original := statements[0], statements[1]
	if !ast.IsIfStatement(guard) ||
		guard.AsIfStatement().ElseStatement != nil ||
		!ast.IsBlock(guard.AsIfStatement().ThenStatement) ||
		len(tsx.Statements(guard.AsIfStatement().ThenStatement)) != 1 ||
		!ast.IsReturnStatement(original) ||
		!isIdentifierUse(tsx.Unreparse(original.Expression()), item, typeChecker) {
		return false
	}
	test := tsx.Unreparse(guard.AsIfStatement().Expression)
	rewrite := tsx.Statements(guard.AsIfStatement().ThenStatement)[0]
	if !ast.IsBinaryExpression(test) {
		return false
	}
	comparison := test.AsBinaryExpression()
	left, right := tsx.Unreparse(comparison.Left), tsx.Unreparse(comparison.Right)
	return comparison.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken &&
		ast.IsTypeOfExpression(left) &&
		isIdentifierUse(tsx.Unreparse(left.Expression()), item, typeChecker) &&
		ast.IsStringLiteral(right) &&
		right.Text() == "string" &&
		ast.IsReturnStatement(rewrite) &&
		isStringResult(rewrite.Expression(), item, typeChecker)
}

func safeArrayUse(reference *ast.Node, list string, typeChecker *checker.Checker) bool {
	access := tsx.Parent(reference)
	if !ast.IsPropertyAccessExpression(access) ||
		tsx.Unreparse(access.Expression()) != reference ||
		access.Name().Text() != list ||
		access.QuestionDotToken() != nil {
		return false
	}
	use := tsx.Parent(access)
	if ast.IsIfStatement(use) {
		return tsx.Unreparse(use.Expression()) == access
	}
	if ast.IsBinaryExpression(use) && tsx.Unreparse(use.AsBinaryExpression().Left) == access &&
		use.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return mapPreservesObject(tsx.Unreparse(use.AsBinaryExpression().Right), reference, list, typeChecker)
	}
	if !ast.IsPropertyAccessExpression(use) || tsx.Unreparse(use.Expression()) != access || use.Name().Text() != "map" {
		return false
	}
	call := tsx.Parent(use)
	assignment := tsx.Parent(call)
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != use || !ast.IsBinaryExpression(assignment) {
		return false
	}
	assigned := assignment.AsBinaryExpression()
	assignedLeft := tsx.Unreparse(assigned.Left)
	return tsx.Unreparse(assigned.Right) == call &&
		assigned.OperatorToken.Kind == ast.KindEqualsToken &&
		ast.IsPropertyAccessExpression(assignedLeft) &&
		assignedLeft.Name().Text() == list &&
		declarationAt(tsx.Unreparse(assignedLeft.Expression()), typeChecker) == declarationAt(reference, typeChecker) &&
		mapPreservesObject(call, reference, list, typeChecker)
}

func mapPreservesObject(expression *ast.Node, receiver *ast.Node, list string, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(expression) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(expression.Expression())) ||
		tsx.Unreparse(expression.Expression()).Name().Text() != "map" ||
		len(tsx.Arguments(expression)) != 1 {
		return false
	}
	array := tsx.Unreparse(tsx.Unreparse(expression.Expression()).Expression())
	return ast.IsPropertyAccessExpression(array) &&
		array.Name().Text() == list &&
		declarationAt(tsx.Unreparse(array.Expression()), typeChecker) == declarationAt(receiver, typeChecker) &&
		isStringBranchMap(tsx.Arguments(expression)[0], typeChecker)
}

func unusedOutsideProjection(producer *ast.Node, reference *ast.Node, binding *ast.Node, list string, typeChecker *checker.Checker) bool {
	if producer.Body() == nil {
		return false
	}
	safe := true
	remaining := 5000
	relmisc.WalkNodes(producer.Body(), func(node *ast.Node) bool {
		remaining--
		if remaining <= 0 {
			safe = false
		}
		if !safe {
			return true
		}
		if ast.IsIdentifier(node) &&
			node != reference &&
			node.Text() == reference.Text() &&
			declarationAt(node, typeChecker) == binding &&
			!(ast.IsBindingElement(tsx.Parent(node)) && tsx.Parent(node).Name() == node) {
			safe = safeArrayUse(node, list, typeChecker)
		}
		return false
	}, nil)
	return safe
}

func onlySchemaParse(schema *ast.Node, receiver *ast.Node, state *frameSpreadState) bool {
	typeChecker := state.typeChecker
	remaining := 16000
	files := state.program.GetSourceFiles()
	if files == nil {
		files = []*ast.SourceFile{ast.GetSourceFileOfNode(schema)}
	}
	for _, file := range files {
		if file.IsDeclarationFile || !strings.Contains(file.Text(), receiver.Text()) {
			continue
		}
		escaped := false
		relmisc.WalkNodes(file.AsNode(), func(node *ast.Node) bool {
			remaining--
			if remaining <= 0 {
				return true
			}
			if !ast.IsIdentifier(node) || node.Text() != receiver.Text() || node == receiver || tsx.Parent(node) == schema {
				return false
			}
			if invocationDeclaration(node, typeChecker) == schema {
				escaped = true
				return true
			}
			return false
		}, nil)
		if escaped || remaining <= 0 {
			return false
		}
	}
	return true
}

type parsedProjectionResult struct {
	value   *ast.Node
	binding *ast.Node
	rootKey string
	input   *ast.Node
}

func parsedProjection(reference *ast.Node, list string, state *frameSpreadState) *parsedProjectionResult {
	typeChecker := state.typeChecker
	binding := declarationAt(reference, typeChecker)
	if binding == nil ||
		!ast.IsBindingElement(binding) ||
		binding.Initializer() != nil ||
		binding.AsBindingElement().DotDotDotToken != nil ||
		!ast.IsObjectBindingPattern(tsx.Parent(binding)) ||
		!ast.IsVariableDeclaration(tsx.Parent(tsx.Parent(binding))) {
		return nil
	}
	declaration := tsx.Parent(tsx.Parent(binding))
	parsed := tsx.Unreparse(declaration.Initializer())
	if !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) ||
		parsed == nil ||
		!ast.IsCallExpression(parsed) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(parsed.Expression())) ||
		parsed.QuestionDotToken() != nil ||
		tsx.Unreparse(parsed.Expression()).QuestionDotToken() != nil ||
		tsx.Unreparse(parsed.Expression()).Name().Text() != "parse" ||
		len(tsx.Arguments(parsed)) != 1 {
		return nil
	}
	receiver := tsx.Unreparse(tsx.Unreparse(parsed.Expression()).Expression())
	schema := declarationAt(receiver, typeChecker)
	rootKeyNode := binding.PropertyName()
	if rootKeyNode == nil {
		rootKeyNode = binding.Name()
	}
	rootKey, _ := propertyName(rootKeyNode)
	if schema == nil ||
		!ast.IsVariableDeclaration(schema) ||
		!ast.IsIdentifier(receiver) ||
		schema.Initializer() == nil ||
		rootKey == "" ||
		!coresyntaxast.HasBitFlag(schema.Parent.Flags, ast.NodeFlagsConst) ||
		ast.GetSourceFileOfNode(schema) != ast.GetSourceFileOfNode(parsed) ||
		!onlySchemaParse(schema, receiver, state) {
		return nil
	}
	dataSchema := schemaField(tsx.Unreparse(schema.Initializer()), rootKey, typeChecker)
	var listSchema, value *ast.Node
	if dataSchema != nil {
		listSchema = schemaField(dataSchema, list, typeChecker)
	}
	if listSchema != nil {
		value = listElementSchema(listSchema, typeChecker)
	}
	if value == nil {
		return nil
	}
	return &parsedProjectionResult{value: value, binding: binding, rootKey: rootKey, input: tsx.Arguments(parsed)[0]}
}

func hasEarlyExit(statement *ast.Node) bool {
	remaining := 5000
	exits := false
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		remaining--
		if remaining <= 0 || ast.IsReturnStatement(node) || ast.IsThrowStatement(node) {
			exits = true
			return true
		}
		if !ast.IsFunctionLike(node) {
			return tsx.ForEachChildUntil(node, visit)
		}
		return false
	}
	visit(statement)
	return exits
}

func alwaysExits(statement *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if depth > 12 {
		return true
	}
	if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
		return true
	}
	if ast.IsBlock(statement) {
		for _, child := range tsx.Statements(statement) {
			if alwaysExits(child, typeChecker, depth+1) {
				return true
			}
		}
		return false
	}
	if !ast.IsIfStatement(statement) {
		return false
	}
	conditional := statement.AsIfStatement()
	condition := skipOuter(conditional.Expression)
	exitsThen := alwaysExits(conditional.ThenStatement, typeChecker, depth+1)
	if coresyntaxast.StaticTruthy(condition, typeChecker) {
		return exitsThen
	}
	exitsElse := conditional.ElseStatement != nil && alwaysExits(conditional.ElseStatement, typeChecker, depth+1)
	if coresyntaxast.StaticFalsy(condition, typeChecker) {
		return exitsElse
	}
	return exitsThen && exitsElse
}

func reachableReturn(returned *ast.Node, typeChecker *checker.Checker) bool {
	block := tsx.Parent(returned)
	if !ast.IsBlock(block) || !ast.IsFunctionLike(tsx.Parent(block)) || tsx.Parent(block).Body() != block {
		return false
	}
	statements := tsx.Statements(block)
	if statements[len(statements)-1] != returned {
		return false
	}
	for _, statement := range statements[:len(statements)-1] {
		if alwaysExits(statement, typeChecker, 0) {
			return false
		}
	}
	return true
}

func returnedField(expression *ast.Node, path []string) *ast.Node {
	current := skipOuter(expression)
	for _, key := range path {
		var next *ast.Node
		if ast.IsObjectLiteralExpression(current) {
			if fields := closedFields(current); fields != nil {
				next, _ = fields.Get(key)
			}
		}
		if next == nil {
			return nil
		}
		current = skipOuter(next)
	}
	return current
}

func satisfiesGuards(expression *ast.Node, guards []frameGuard, typeChecker *checker.Checker) bool {
	for _, guard := range guards {
		field := returnedField(expression, guard.path)
		if field == nil {
			return false
		}
		if guard.truthy {
			if !coresyntaxast.StaticTruthy(field, typeChecker) {
				return false
			}
		} else if !coresyntaxast.StaticFalsy(field, typeChecker) {
			return false
		}
	}
	return true
}

func guardsBlockRender(expression *ast.Node, guards []frameGuard, typeChecker *checker.Checker) bool {
	for _, guard := range guards {
		field := returnedField(expression, guard.path)
		if field == nil {
			continue
		}
		if guard.truthy && coresyntaxast.StaticFalsy(field, typeChecker) {
			return true
		}
		if !guard.truthy && coresyntaxast.StaticTruthy(field, typeChecker) {
			return true
		}
	}
	return false
}

func earlierReturnsCannotRender(statements []*ast.Node, guards []frameGuard, typeChecker *checker.Checker, allowNonRenderingAlternates bool) bool {
	remaining := 5000
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		remaining--
		if remaining <= 0 {
			return true
		}
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsThrowStatement(node) {
			return true
		}
		if ast.IsReturnStatement(node) {
			// A fixed call may always take this return, even when it returns no rendered props.
			if !allowNonRenderingAlternates {
				return true
			}
			expression := node.Expression()
			return expression != nil &&
				!coresyntaxast.StaticNullish(expression, typeChecker) &&
				!guardsBlockRender(expression, guards, typeChecker)
		}
		if ast.IsIfStatement(node) {
			conditional := node.AsIfStatement()
			if !coresyntaxast.StaticFalsy(conditional.Expression, typeChecker) && visit(conditional.ThenStatement) {
				return true
			}
			if conditional.ElseStatement != nil && !coresyntaxast.StaticTruthy(conditional.Expression, typeChecker) {
				return visit(conditional.ElseStatement)
			}
			return false
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	for _, statement := range statements {
		if visit(statement) {
			return false
		}
	}
	return true
}

func inputCannotYieldObject(expression *ast.Node, keys []string) bool {
	current := skipOuter(expression)
	for _, key := range keys {
		if !ast.IsObjectLiteralExpression(current) {
			return false
		}
		fields := closedFields(current)
		if fields == nil {
			return false
		}
		next, found := fields.Get(key)
		if !found {
			return true
		}
		current = skipOuter(next)
	}
	if !ast.IsArrayLiteralExpression(current) {
		return false
	}
	for _, item := range current.Elements() {
		if !ast.IsStringLiteralLike(item) {
			return false
		}
	}
	return true
}

// proveUnnamedFrameSource returns the schema node, or nil where the TypeScript returns undefined.
func proveUnnamedFrameSource(call *ast.Node, resultPath []string, frameProperty string, state *frameSpreadState, guards []frameGuard) *ast.Node {
	if !ast.IsCallExpression(call) || len(resultPath) < 2 {
		return nil
	}
	typeChecker := state.typeChecker
	declaration := invocationDeclaration(tsx.Unreparse(call.Expression()), typeChecker)
	if declaration == nil {
		return nil
	}
	var producer *ast.Node
	if ast.IsFunctionDeclaration(declaration) {
		producer = declaration
	} else if ast.IsVariableDeclaration(declaration) &&
		coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) &&
		declaration.Initializer() != nil &&
		ast.IsArrowFunction(tsx.Unreparse(declaration.Initializer())) {
		producer = tsx.Unreparse(declaration.Initializer())
	}
	if producer == nil || producer.Body() == nil || !ast.IsBlock(producer.Body()) ||
		!ast.HasSyntacticModifier(producer, ast.ModifierFlagsAsync) {
		return nil
	}
	list := resultPath[len(resultPath)-1]
	statements := tsx.Statements(producer.Body())
	if list == "" || len(statements) == 0 {
		return nil
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil || !reachableReturn(last, typeChecker) {
		return nil
	}
	hasUncertainArgument := false
	for _, argument := range tsx.Arguments(call) {
		if !coresyntaxast.StaticTruthy(argument, typeChecker) && !coresyntaxast.StaticFalsy(argument, typeChecker) {
			hasUncertainArgument = true
			break
		}
	}
	if !earlierReturnsCannotRender(statements[:len(statements)-1], guards, typeChecker, hasUncertainArgument) ||
		!satisfiesGuards(last.Expression(), guards, typeChecker) {
		return nil
	}
	node := returnedField(last.Expression(), resultPath[:len(resultPath)-1])
	if node == nil || !ast.IsIdentifier(node) {
		return nil
	}
	projection := parsedProjection(node, list, state)
	if projection == nil || !unusedOutsideProjection(producer, node, projection.binding, list, typeChecker) {
		return nil
	}
	parameterIndex := -1
	for index, parameter := range tsx.Parameters(producer) {
		if isIdentifierUse(projection.input, parameter, typeChecker) {
			parameterIndex = index
			break
		}
	}
	input := projection.input
	if parameterIndex >= 0 {
		input = nil
		if arguments := tsx.Arguments(call); parameterIndex < len(arguments) {
			input = arguments[parameterIndex]
		}
	}
	if input != nil && inputCannotYieldObject(input, []string{projection.rootKey, list}) {
		return nil
	}
	schema := schemaField(projection.value, frameProperty, typeChecker)
	var wrapped *ast.Node
	if schema != nil {
		wrapped = schemaMethod(schema, "object", typeChecker)
	}
	var fields *jskit.Map[string, *ast.Node]
	if wrapped != nil && ast.IsObjectLiteralExpression(wrapped) {
		fields = closedFields(wrapped)
	}
	if fields == nil {
		return nil
	}
	for _, name := range fields.Keys() {
		field, _ := fields.Get(name)
		if iframePresentationProps[jskit.ToLowerCase(name)] || !knownStringSchema(field, typeChecker) {
			return nil
		}
	}
	return schema
}
