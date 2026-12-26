package a11ycore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A class field is mutable. Only rely on a local arrow that cancels at
// entry and has no visible replacement before it reaches the button.
func cancellingButtonField(attribute, reference *ast.Node, typeChecker *checker.Checker) *ast.Node {
	opening := attribute.Parent.Parent
	if !ast.IsIdentifier(opening.TagName()) || opening.TagName().Text() != "button" {
		return nil
	}
	for _, prop := range jsxProperties(opening) {
		if !ast.IsJsxAttribute(prop) || !ast.IsIdentifier(prop.Name()) || prop.Name().Text() == "type" {
			return nil
		}
	}
	file := ast.GetSourceFileOfNode(attribute)
	if file.Identifiers["preventDefault"] == "" {
		return nil
	}
	if reference.Expression().Kind != ast.KindThisKeyword {
		reference = forwardedButtonField(reference, typeChecker)
		if reference == nil {
			return nil
		}
	}
	handler := localClickField(reference, typeChecker)
	if handler == nil || len(tsx.Parameters(handler)) != 1 || !cancelsDefaultFirst(attribute, handler, typeChecker) {
		return nil
	}
	return handler
}

func localClickField(reference *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if reference == nil || !ast.IsPropertyAccessExpression(reference) || reference.Expression().Kind != ast.KindThisKeyword {
		return nil
	}
	container := ast.GetThisContainer(reference, false, true)
	if !(ast.IsMethodDeclaration(container) || ast.IsPropertyDeclaration(container)) ||
		!ast.IsClassLike(container.Parent) || tsx.HasModifier(container, ast.KindStaticKeyword) {
		return nil
	}
	var field *ast.Node
	for _, member := range container.Parent.Members() {
		if !ast.IsPropertyDeclaration(member) || !ast.IsIdentifier(member.Name()) || member.Name().Text() != reference.Name().Text() {
			continue
		}
		if field != nil || tsx.HasModifier(member, ast.KindStaticKeyword) {
			return nil
		}
		field = member
	}
	if field == nil || field.Initializer() == nil || (typeChecker != nil && astkit.ValueDeclaration(reference.Name(), typeChecker) != field) {
		return nil
	}
	handler := unwrapExpression(field.Initializer())
	if !ast.IsArrowFunction(handler) {
		return nil
	}
	var replaced func(*ast.Node) bool
	replaced = func(node *ast.Node) bool {
		if (ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) &&
			(ast.IsAssignmentTarget(node) || ast.IsDeleteExpression(node.Parent)) &&
			staticMemberNameIs(node, reference.Name().Text()) {
			return true
		}
		return node.ForEachChild(replaced)
	}
	if ast.GetSourceFileOfNode(reference).ForEachChild(replaced) {
		return nil
	}
	return handler
}

// Follow one prop through a private component used exactly once. Any other
// use, spread or duplicate prop leaves the event handler unknown.
func forwardedButtonField(reference *ast.Node, typeChecker *checker.Checker) *ast.Node {
	receiver := reference.Expression()
	if typeChecker == nil || !ast.IsIdentifier(receiver) {
		return nil
	}
	param := astkit.ValueDeclaration(receiver, typeChecker)
	if param == nil {
		return nil
	}
	if ast.IsBindingElement(param) && param.AsBindingElement().DotDotDotToken != nil && ast.IsObjectBindingPattern(param.Parent) {
		// A property removed by destructuring is absent from the rest object.
		for _, item := range param.Parent.Elements() {
			if item == param {
				continue
			}
			if !ast.IsBindingElement(item) || item.AsBindingElement().PropertyName != nil ||
				!ast.IsIdentifier(item.Name()) || item.Name().Text() == reference.Name().Text() {
				return nil
			}
		}
		param = param.Parent.Parent
	}
	if !ast.IsParameterDeclaration(param) || !ast.IsArrowFunction(param.Parent) ||
		tsx.Parameters(param.Parent)[0] != param || !isElementNode(unwrapExpression(param.Parent.Body())) {
		return nil
	}
	component := param.Parent.Parent
	if !ast.IsVariableDeclaration(component) || !ast.IsIdentifier(component.Name()) || !hasConstFlag(component) ||
		ast.GetCombinedModifierFlags(component)&ast.ModifierFlagsExport != 0 {
		return nil
	}
	var opening *ast.Node
	var ambiguous func(*ast.Node) bool
	ambiguous = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node != component.Name() && node.Text() == component.Name().Text() {
			if opening != nil || !ast.IsJsxSelfClosingElement(node.Parent) || node.Parent.TagName() != node {
				return true
			}
			opening = node.Parent
		}
		return node.ForEachChild(ambiguous)
	}
	if ast.GetSourceFileOfNode(reference).ForEachChild(ambiguous) || opening == nil {
		return nil
	}
	var field *ast.Node
	for _, prop := range jsxProperties(opening) {
		if !ast.IsJsxAttribute(prop) {
			return nil
		}
		if attributeNameText(prop) != reference.Name().Text() {
			continue
		}
		value := prop.AsJsxAttribute().Initializer
		if field != nil || value == nil || !ast.IsJsxExpression(value) || value.Expression() == nil {
			return nil
		}
		field = value.Expression()
		if !ast.IsPropertyAccessExpression(field) || field.Expression().Kind != ast.KindThisKeyword {
			return nil
		}
	}
	return field
}

func safeDeclaration(declaration *ast.Node, event string) bool {
	name := declaration.Name()
	if !ast.IsIdentifier(name) || name.Text() == event {
		return false
	}
	if declaration.Initializer() == nil {
		return true
	}
	value := skipOuterExpressions(declaration.Initializer())
	return ast.IsLiteralExpression(value) ||
		ast.IsArrowFunction(value) ||
		ast.IsFunctionExpression(value) ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword
}

// replacesGlobalLog: the TS memoizes the answer per source file in a module-level WeakMap. Go has no package-level
// mutable state and this function has no context to key a cache on, so the answer is computed on every call; it only
// runs for a click handler whose statement is a `console.log` with literal arguments, and the answer does not change.
func replacesGlobalLog(file *ast.SourceFile, typeChecker *checker.Checker) bool {
	references, _ := sharedmisc.IdentifiersByName(file.AsNode()).Get("console")
	for _, reference := range references {
		access := tsx.Parent(reference)
		writesLog := (ast.IsPropertyAccessExpression(access) || ast.IsElementAccessExpression(access)) &&
			access.Expression() == reference &&
			staticMemberNameIs(access, "log") &&
			(ast.IsAssignmentTarget(access) || ast.IsDeleteExpression(tsx.Parent(access)))
		if (writesLog || ast.IsAssignmentTarget(reference)) && coresyntaxast.IsUnshadowedGlobal(reference, "console", typeChecker) {
			return true
		}
	}
	return false
}

// staticMemberNameIs is `staticMemberName(access) === name`. Go-only helper.
func staticMemberNameIs(access *ast.Node, name string) bool {
	memberName, isStatic := coresyntaxast.StaticMemberName(access)
	return isStatic && memberName == name
}

func simpleLog(expression *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(expression) || !ast.IsPropertyAccessExpression(tsx.Unreparse(expression.Expression())) {
		return false
	}
	method := tsx.Unreparse(expression.Expression())
	if typeChecker == nil || method.Name().Text() != "log" ||
		!coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(method.Expression()), "console", typeChecker) {
		return false
	}
	for _, argument := range tsx.Arguments(expression) {
		if !ast.IsLiteralExpression(argument) {
			return false
		}
	}
	return !replacesGlobalLog(ast.GetSourceFileOfNode(expression), typeChecker)
}

// Only an immutable binding keeps its truth value between rendering the
// button and clicking it. Properties can change even on a const object.
func renderCondition(expression *ast.Node, typeChecker *checker.Checker) (binding *ast.Node, negated bool) {
	expression = unwrapExpression(expression)
	if ast.IsPrefixUnaryExpression(expression) && expression.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		negated = true
		expression = unwrapExpression(expression.AsPrefixUnaryExpression().Operand)
	}
	if !ast.IsIdentifier(expression) {
		return nil, false
	}
	binding = astkit.ValueDeclaration(expression, typeChecker)
	if binding == nil {
		return nil, false
	}
	declaration := binding
	if ast.IsBindingElement(binding) {
		declaration = binding.Parent.Parent
	}
	if !ast.IsVariableDeclaration(declaration) || !hasConstFlag(declaration) || declaration.Initializer() == nil {
		return nil, false
	}
	return binding, negated
}

func renderExcludesReturn(attribute, statement *ast.Node, typeChecker *checker.Checker) bool {
	guard := statement.AsIfStatement()
	if typeChecker == nil || guard.ElseStatement != nil || !ast.IsReturnStatement(guard.ThenStatement) {
		return false
	}
	opening := attribute.Parent.Parent
	if !ast.IsIdentifier(opening.TagName()) || opening.TagName().Text() != "button" {
		return false
	}
	for branch := opening; branch.Parent != nil && !ast.IsFunctionLike(branch.Parent); branch = branch.Parent {
		if !ast.IsConditionalExpression(branch.Parent) {
			continue
		}
		choice := branch.Parent.AsConditionalExpression()
		if branch == choice.Condition {
			return false
		}
		rendered, inverted := renderCondition(choice.Condition, typeChecker)
		blocked, negated := renderCondition(guard.Expression, typeChecker)
		truthyAtRender := (branch == choice.WhenTrue) != inverted
		return rendered != nil && rendered == blocked && truthyAtRender == negated
	}
	return false
}

// Cancellation must happen before any reachable return, branch or wait.
func cancelsDefaultFirst(attribute, handler *ast.Node, typeChecker *checker.Checker) bool {
	if handler == nil || handler.BodyData().AsteriskToken != nil {
		return false
	}
	parameters := tsx.Parameters(handler)
	if len(parameters) == 0 {
		return false
	}
	first := parameters[0]
	if first.AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(first.Name()) {
		return false
	}
	event := first.Name().Text()
	body := handler.Body()
	if !ast.IsBlock(body) {
		return expressionEffect(body, event, typeChecker) == effectCancels
	}
	for _, statement := range tsx.Statements(body) {
		if ast.IsEmptyStatement(statement) {
			continue
		}
		if ast.IsVariableStatement(statement) {
			if !safeDeclarations(statement, event) {
				return false
			}
			continue
		}
		if ast.IsIfStatement(statement) && renderExcludesReturn(attribute, statement, typeChecker) {
			continue
		}
		if !ast.IsExpressionStatement(statement) {
			return false
		}
		expression := statement.AsExpressionStatement().Expression
		result := expressionEffect(expression, event, typeChecker)
		if result == effectCancels {
			return true
		}
		if result == effectActivates && !simpleLog(expression, typeChecker) {
			return false
		}
	}
	return false
}

func safeDeclarations(statement *ast.Node, event string) bool {
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if !safeDeclaration(declaration, event) {
			return false
		}
	}
	return true
}
