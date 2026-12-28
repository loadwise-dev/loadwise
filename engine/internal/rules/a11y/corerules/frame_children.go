package corerules

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	wrapperDepthLimit = 12
	nodeBudget        = 3500
)

var containers = map[string]bool{"article": true, "aside": true, "div": true, "footer": true, "header": true, "main": true, "nav": true, "section": true}
var potentialVisibilityAttributes = map[string]bool{
	"hidden":                  true,
	"aria-hidden":             true,
	"inert":                   true,
	"style":                   true,
	"popover":                 true,
	"dangerouslySetInnerHTML": true,
}

var lineBreak = jsre.MustCompile(`[\r\n]`, "")

// value is `Value`: a boolean (bool), null (nullMarker), undefined (nil), the `child` symbol (childMarker), the
// `unknown` symbol (unknownMarker) or Props (*props, compared by identity as the TypeScript Map is).
type value interface{}

type childMarker struct{}   // the `forwarded child` symbol
type unknownMarker struct{} // the `unknown` symbol
type nullMarker struct{}    // null

// props is `Props`; lookups only, so the key order is not kept.
type props struct {
	values map[string]value
}

func newProps() *props {
	return &props{values: map[string]value{}}
}

// copyOfProps is `new Map(props)`.
func copyOfProps(source *props) *props {
	copied := newProps()
	for name, entry := range source.values {
		copied.values[name] = entry
	}
	return copied
}

// environment is `Environment`: bindings is a Map keyed by declaration, instance is optional.
type environment struct {
	bindings map[*ast.Node]value
	instance *props
}

// providerContract is ProviderContract.
type providerContract func(tag *ast.Node, typeChecker *checker.Checker) bool

func isUnknown(candidate value) bool {
	_, unknown := candidate.(unknownMarker)
	return unknown
}

func isChild(candidate value) bool {
	_, child := candidate.(childMarker)
	return child
}

func componentDeclaration(tag *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(tag)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	return valueOrFirstDeclaration(symbol)
}

// valueOrFirstDeclaration is `symbol?.valueDeclaration ?? symbol?.declarations?.[0]`.
func valueOrFirstDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

// staticPropertyName is the text of an identifier or string literal; ok is false where the TypeScript returns undefined.
func staticPropertyName(node *ast.Node) (name string, ok bool) {
	if node != nil && (ast.IsIdentifier(node) || ast.IsStringLiteral(node)) {
		return node.Text(), true
	}
	return "", false
}

func propertyValue(owner value, name string) value {
	if ownerProps, isMap := owner.(*props); isMap {
		return ownerProps.values[name]
	}
	return unknownMarker{}
}

// booleanValue returns unknownMarker or a bool.
func booleanValue(candidate value) value {
	if isUnknown(candidate) {
		return unknownMarker{}
	}
	switch typed := candidate.(type) {
	case nil:
		return false
	case nullMarker:
		return false
	case bool:
		return typed
	}
	return true
}

func identifierValue(identifier *ast.Node, env *environment, typeChecker *checker.Checker) value {
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(identifier); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration != nil {
		if bound, known := env.bindings[declaration]; known {
			return bound
		}
	}
	return unknownMarker{}
}

func valueOf(expression *ast.Node, env *environment, typeChecker *checker.Checker) value {
	node := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsIdentifier(node) {
		return identifierValue(node, env, typeChecker)
	}
	switch node.Kind {
	case ast.KindTrueKeyword:
		return true
	case ast.KindFalseKeyword:
		return false
	case ast.KindNullKeyword:
		return nullMarker{}
	case ast.KindThisKeyword:
		if env.instance != nil {
			return env.instance
		}
		return unknownMarker{}
	}
	if ast.IsPropertyAccessExpression(node) && node.QuestionDotToken() == nil {
		return propertyValue(valueOf(node.Expression(), env, typeChecker), node.Name().Text())
	}
	if ast.IsPrefixUnaryExpression(node) && node.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		operand := booleanValue(valueOf(node.AsPrefixUnaryExpression().Operand, env, typeChecker))
		if isUnknown(operand) {
			return unknownMarker{}
		}
		return !operand.(bool)
	}
	if !ast.IsBinaryExpression(node) {
		return unknownMarker{}
	}
	binary := node.AsBinaryExpression()
	left := valueOf(binary.Left, env, typeChecker)
	operator := binary.OperatorToken.Kind
	if operator == ast.KindAmpersandAmpersandToken && booleanValue(left) == false {
		return left
	}
	if operator == ast.KindAmpersandAmpersandToken && booleanValue(left) == true {
		return valueOf(binary.Right, env, typeChecker)
	}
	right := valueOf(binary.Right, env, typeChecker)
	if isUnknown(left) || isUnknown(right) {
		return unknownMarker{}
	}
	if operator == ast.KindEqualsEqualsEqualsToken {
		return left == right
	}
	if operator == ast.KindExclamationEqualsEqualsToken {
		return left != right
	}
	return unknownMarker{}
}

func bindProps(parameter *ast.Node, parameterProps *props, typeChecker *checker.Checker) *environment {
	bindings := map[*ast.Node]value{}
	declaration := parameter.AsParameterDeclaration()
	if declaration.DotDotDotToken != nil || declaration.Initializer != nil {
		return nil
	}
	name := parameter.Name()
	if ast.IsIdentifier(name) {
		return &environment{bindings: map[*ast.Node]value{parameter: parameterProps}}
	}
	if !ast.IsObjectBindingPattern(name) {
		return nil
	}
	rest := copyOfProps(parameterProps)
	for _, part := range name.Elements() {
		if !ast.IsIdentifier(part.Name()) {
			return nil
		}
		element := part.AsBindingElement()
		if element.DotDotDotToken != nil {
			bindings[part] = copyOfProps(rest)
			continue
		}
		key := element.PropertyName
		if key == nil {
			key = part.Name()
		}
		propertyName, named := staticPropertyName(key)
		if !named {
			return nil
		}
		entry := rest.values[propertyName]
		delete(rest.values, propertyName)
		if entry == nil && element.Initializer != nil {
			bindings[part] = valueOf(element.Initializer, &environment{bindings: bindings}, typeChecker)
		} else {
			bindings[part] = entry
		}
	}
	return &environment{bindings: bindings}
}

func hasExplicitJsxChild(node *ast.Node) bool {
	if ast.IsJsxText(node) {
		text := node.AsJsxText().Text
		return jskit.Trim(text) != "" || (text != "" && !lineBreak.Test(text))
	}
	return !ast.IsJsxExpression(node) || node.AsJsxExpression().Expression != nil
}

func hasExternalDefaults(component *ast.Node, typeChecker *checker.Checker) bool {
	sourceFile := ast.GetSourceFileOfNode(component)
	if !strings.Contains(sourceFile.Text(), "defaultProps") {
		return false
	}
	found := false
	remaining := nodeBudget
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		remaining--
		if remaining <= 0 {
			found = true
			return true
		}
		if !ast.IsPropertyAccessExpression(node) || node.Name().Text() != "defaultProps" || !ast.IsIdentifier(node.Expression()) {
			return false
		}
		if componentDeclaration(node.Expression(), typeChecker) == component {
			found = true
			return true
		}
		return false
	}, nil)
	return found
}

func renderSlot(node *ast.Node) bool {
	outer := tsx.Parent(node)
	if ast.IsReturnStatement(outer) {
		return tsx.Unreparse(outer.Expression()) == node
	}
	if ast.IsArrowFunction(outer) {
		return outer.Body() == node
	}
	if ast.IsJsxExpression(outer) {
		return !ast.IsJsxAttribute(outer.Parent) || nodeText(outer.Parent.Name()) == "children"
	}
	if ast.IsConditionalExpression(outer) {
		conditional := outer.AsConditionalExpression()
		return (conditional.WhenTrue == node || conditional.WhenFalse == node) && renderSlot(outer)
	}
	return ast.IsParenthesizedExpression(outer) && renderSlot(outer)
}

func isUnsafePropRead(read *ast.Node) bool {
	parent := tsx.Parent(read)
	if ast.IsElementAccessExpression(parent) ||
		ast.IsDeleteExpression(parent) ||
		ast.IsPostfixUnaryExpression(parent) ||
		(ast.IsPrefixUnaryExpression(parent) && parent.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken) {
		return true
	}
	if !ast.IsBinaryExpression(parent) {
		return false
	}
	binary := parent.AsBinaryExpression()
	return tsx.Unreparse(binary.Left) == read &&
		binary.OperatorToken.Kind >= ast.KindFirstAssignment &&
		binary.OperatorToken.Kind <= ast.KindLastAssignment
}

func writesKnownBinding(node *ast.Node, env *environment, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(node) || !ast.IsAssignmentTarget(node) {
		return false
	}
	var binding *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(node); symbol != nil {
		binding = symbol.ValueDeclaration
	}
	if binding == nil {
		return false
	}
	_, known := env.bindings[binding]
	return known
}

func referencesAreSafe(body *ast.Node, env *environment, typeChecker *checker.Checker) bool {
	safe := true
	remaining := nodeBudget
	relmisc.WalkNodes(body, func(node *ast.Node) bool {
		remaining--
		if remaining <= 0 {
			safe = false
		}
		if !safe {
			return true
		}
		if !ast.IsIdentifier(node) && node.Kind != ast.KindThisKeyword {
			return false
		}
		if ast.IsIdentifier(node) && ast.IsPropertyAccessExpression(tsx.Parent(node)) && tsx.Parent(node).Name() == node {
			return false
		}
		if writesKnownBinding(node, env, typeChecker) {
			safe = false
			return false
		}
		var read value
		if ast.IsIdentifier(node) {
			read = identifierValue(node, env, typeChecker)
		} else if env.instance != nil {
			read = env.instance
		}
		if isChild(read) {
			safe = renderSlot(node)
			return false
		}
		if _, isMap := read.(*props); !isMap {
			return false
		}
		// Keep the whole prop object out of arbitrary calls, aliases and writes.
		if ast.IsJsxSpreadAttribute(tsx.Parent(node)) {
			return false
		}
		access := node
		for ast.IsPropertyAccessExpression(tsx.Parent(access)) && tsx.Unreparse(tsx.Parent(access).Expression()) == access {
			access = tsx.Parent(access)
		}
		if !ast.IsPropertyAccessExpression(access) {
			safe = false
			return false
		}
		if isChild(valueOf(access, env, typeChecker)) {
			safe = renderSlot(access)
			return false
		}
		if isUnsafePropRead(access) {
			safe = false
		}
		return false
	}, nil)
	return safe
}

func reactComponentClass(component *ast.Node, typeChecker *checker.Checker) bool {
	var bases []*ast.Node
	if clauses := component.ClassLikeData().HeritageClauses; clauses != nil {
		for _, clause := range clauses.Nodes {
			if clause.AsHeritageClause().Token == ast.KindExtendsKeyword {
				bases = clause.AsHeritageClause().Types.Nodes
				break
			}
		}
	}
	if len(bases) != 1 {
		return false
	}
	base := tsx.Unreparse(bases[0].Expression())
	if ast.IsPropertyAccessExpression(base) && base.Name().Text() == "Component" {
		binding := securitybindings.ImportedFrom(tsx.Unreparse(base.Expression()), typeChecker)
		return binding != nil && binding.Module == "react" && (exportedIs(binding.Exported, "default") || exportedIs(binding.Exported, "*"))
	}
	binding := securitybindings.ImportedFrom(base, typeChecker)
	return binding != nil && binding.Module == "react" && exportedIs(binding.Exported, "Component")
}

// exportedIs is `binding.exported === name` for an optional exported name.
func exportedIs(exported *string, name string) bool {
	return exported != nil && *exported == name
}

type firstRenderResult struct {
	body *ast.Node
	env  *environment
}

func firstRender(component *ast.Node, componentProps *props, typeChecker *checker.Checker) *firstRenderResult {
	members := component.Members()
	if !reactComponentClass(component, typeChecker) {
		return nil
	}
	for _, member := range members {
		if ast.IsConstructorDeclaration(member) {
			continue
		}
		if ast.IsMethodDeclaration(member) {
			if methodName, named := staticPropertyName(member.Name()); named && (methodName == "render" || methodName == "componentDidCatch") {
				continue
			}
		}
		return nil
	}
	var constructor, render *ast.Node
	for _, member := range members {
		if constructor == nil && ast.IsConstructorDeclaration(member) {
			constructor = member
		}
		if render == nil && ast.IsMethodDeclaration(member) {
			if methodName, named := staticPropertyName(member.Name()); named && methodName == "render" {
				render = member
			}
		}
	}
	var constructorBody []*ast.Node
	hasConstructorBody := false
	if constructor != nil && constructor.Body() != nil {
		constructorBody, hasConstructorBody = tsx.Statements(constructor.Body()), true
	}
	if constructor == nil || len(tsx.Parameters(constructor)) != 1 ||
		!hasConstructorBody || len(constructorBody) != 2 ||
		render == nil || render.Body() == nil || len(tsx.Parameters(render)) != 0 {
		return nil
	}
	superCall, initialize := constructorBody[0], constructorBody[1]
	parameter := tsx.Parameters(constructor)[0]
	if !ast.IsExpressionStatement(superCall) ||
		!ast.IsCallExpression(tsx.Unreparse(superCall.Expression())) ||
		tsx.Unreparse(tsx.Unreparse(superCall.Expression()).Expression()).Kind != ast.KindSuperKeyword ||
		len(tsx.Arguments(tsx.Unreparse(superCall.Expression()))) != 1 ||
		declarationOfSymbol(typeChecker.GetSymbolAtLocation(tsx.Arguments(tsx.Unreparse(superCall.Expression()))[0])) != parameter ||
		!ast.IsExpressionStatement(initialize) ||
		!ast.IsBinaryExpression(tsx.Unreparse(initialize.Expression())) {
		return nil
	}
	assignment := tsx.Unreparse(initialize.Expression()).AsBinaryExpression()
	left, right := tsx.Unreparse(assignment.Left), tsx.Unreparse(assignment.Right)
	if assignment.OperatorToken.Kind != ast.KindEqualsToken ||
		!ast.IsPropertyAccessExpression(left) ||
		tsx.Unreparse(left.Expression()).Kind != ast.KindThisKeyword ||
		left.Name().Text() != "state" ||
		!ast.IsObjectLiteralExpression(right) {
		return nil
	}
	state := newProps()
	for _, property := range right.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return nil
		}
		name, named := staticPropertyName(property.Name())
		if !named || tsx.Unreparse(property.Initializer()).Kind != ast.KindNullKeyword {
			return nil
		}
		if _, duplicate := state.values[name]; duplicate {
			return nil
		}
		state.values[name] = nullMarker{}
	}
	instance := newProps()
	instance.values["props"] = componentProps
	instance.values["state"] = state
	return &firstRenderResult{body: render.Body(), env: &environment{bindings: map[*ast.Node]value{}, instance: instance}}
}

// declarationOfSymbol is `symbol?.valueDeclaration`.
func declarationOfSymbol(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

type childForwardingProof struct {
	remaining   int
	typeChecker *checker.Checker
	provider    providerContract
}

func newChildForwardingProof(typeChecker *checker.Checker, provider providerContract) *childForwardingProof {
	return &childForwardingProof{remaining: nodeBudget, typeChecker: typeChecker, provider: provider}
}

// addVisibleSpread copies a spread into the props, unless one of its names could hide the element.
func (result *props) addVisibleSpread(spread *props) bool {
	for name := range spread.values {
		if potentialVisibilityAttributes[name] {
			return false
		}
	}
	for name, entry := range spread.values {
		result.values[name] = entry
	}
	return true
}

func (proof *childForwardingProof) openingProps(opening *ast.Node, env *environment, carriesChild bool) *props {
	result := newProps()
	for _, attribute := range opening.Attributes().Properties() {
		if ast.IsJsxSpreadAttribute(attribute) {
			spread, isMap := valueOf(attribute.Expression(), env, proof.typeChecker).(*props)
			if !isMap || !result.addVisibleSpread(spread) {
				return nil
			}
			continue
		}
		name := nodeText(attribute.Name())
		initializer := attribute.AsJsxAttribute().Initializer
		if potentialVisibilityAttributes[name] {
			return nil
		}
		switch {
		case initializer == nil:
			result.values[name] = true
		case ast.IsJsxExpression(initializer) && initializer.AsJsxExpression().Expression != nil:
			result.values[name] = valueOf(initializer.AsJsxExpression().Expression, env, proof.typeChecker)
		default:
			result.values[name] = unknownMarker{}
		}
	}
	if carriesChild {
		result.values["children"] = childMarker{}
	}
	return result
}

func (proof *childForwardingProof) component(opening *ast.Node, openingProps *props, depth int) bool {
	if depth > wrapperDepthLimit {
		return false
	}
	proof.remaining--
	if proof.remaining <= 0 || !isChild(openingProps.values["children"]) {
		return false
	}
	tag := opening.TagName()
	if !ast.IsIdentifier(tag) {
		return false
	}
	if proof.provider(tag, proof.typeChecker) {
		return true
	}
	declaration := componentDeclaration(tag, proof.typeChecker)
	if declaration == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return false
	}
	if hasExternalDefaults(declaration, proof.typeChecker) {
		return false
	}
	if ast.IsClassDeclaration(declaration) {
		initial := firstRender(declaration, openingProps, proof.typeChecker)
		return initial != nil &&
			referencesAreSafe(initial.body, initial.env, proof.typeChecker) &&
			proof.statements(tsx.Statements(initial.body), initial.env, depth)
	}
	var callable *ast.Node
	if ast.IsFunctionDeclaration(declaration) {
		callable = declaration
	} else if ast.IsVariableDeclaration(declaration) &&
		declaration.Parent.Flags&ast.NodeFlagsConst != 0 &&
		declaration.Initializer() != nil &&
		(ast.IsArrowFunction(tsx.Unreparse(declaration.Initializer())) || ast.IsFunctionExpression(tsx.Unreparse(declaration.Initializer()))) {
		callable = tsx.Unreparse(declaration.Initializer())
	}
	if callable == nil || callable.Body() == nil || callable.BodyData().AsteriskToken != nil ||
		len(tsx.Parameters(callable)) != 1 || ast.HasSyntacticModifier(callable, ast.ModifierFlagsAsync) {
		return false
	}
	env := bindProps(tsx.Parameters(callable)[0], openingProps, proof.typeChecker)
	if env == nil || !referencesAreSafe(callable.Body(), env, proof.typeChecker) {
		return false
	}
	if ast.IsBlock(callable.Body()) {
		return proof.statements(tsx.Statements(callable.Body()), env, depth)
	}
	return proof.expression(callable.Body(), env, depth)
}

func (proof *childForwardingProof) statements(statements []*ast.Node, env *environment, depth int) bool {
	for index, statement := range statements {
		proof.remaining--
		if proof.remaining <= 0 {
			return false
		}
		if ast.IsReturnStatement(statement) {
			return statement.Expression() != nil && proof.expression(statement.Expression(), env, depth)
		}
		if ast.IsIfStatement(statement) {
			conditional := statement.AsIfStatement()
			guard := booleanValue(valueOf(conditional.Expression, env, proof.typeChecker))
			tail := statements[index+1:]
			branch := func(arm *ast.Node) bool {
				remainder := append([]*ast.Node{}, tail...)
				if arm != nil {
					armStatements := []*ast.Node{arm}
					if ast.IsBlock(arm) {
						armStatements = tsx.Statements(arm)
					}
					remainder = append(append([]*ast.Node{}, armStatements...), tail...)
				}
				return proof.statements(remainder, env, depth)
			}
			if isUnknown(guard) {
				return branch(conditional.ThenStatement) && branch(conditional.ElseStatement)
			}
			if guard.(bool) {
				return branch(conditional.ThenStatement)
			}
			return branch(conditional.ElseStatement)
		}
		if !ast.IsVariableStatement(statement) && !ast.IsExpressionStatement(statement) {
			return false
		}
	}
	return false
}

func isJsxElementLike(node *ast.Node) bool {
	return ast.IsJsxElement(node) || ast.IsJsxFragment(node) || ast.IsJsxSelfClosingElement(node)
}

func (proof *childForwardingProof) expression(expression *ast.Node, env *environment, depth int) bool {
	proof.remaining--
	if proof.remaining <= 0 {
		return false
	}
	node := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if isChild(valueOf(node, env, proof.typeChecker)) {
		return true
	}
	if ast.IsConditionalExpression(node) {
		conditional := node.AsConditionalExpression()
		guard := booleanValue(valueOf(conditional.Condition, env, proof.typeChecker))
		if isUnknown(guard) {
			return proof.expression(conditional.WhenTrue, env, depth) && proof.expression(conditional.WhenFalse, env, depth)
		}
		if guard.(bool) {
			return proof.expression(conditional.WhenTrue, env, depth)
		}
		return proof.expression(conditional.WhenFalse, env, depth)
	}
	if !isJsxElementLike(node) {
		return false
	}
	var children []*ast.Node
	hasChildren := !ast.IsJsxSelfClosingElement(node)
	if hasChildren {
		children = node.Children().Nodes
	}
	carriesChild := false
	for _, childNode := range children {
		var carries bool
		if ast.IsJsxExpression(childNode) {
			jsxExpression := childNode.AsJsxExpression()
			carries = jsxExpression.Expression != nil && jsxExpression.DotDotDotToken == nil &&
				proof.expression(jsxExpression.Expression, env, depth)
		} else {
			carries = isJsxElementLike(childNode) && proof.expression(childNode, env, depth)
		}
		if carries {
			carriesChild = true
			break
		}
	}
	if ast.IsJsxFragment(node) {
		return carriesChild
	}
	opening := node
	if ast.IsJsxElement(node) {
		opening = node.AsJsxElement().OpeningElement
	}
	openingProps := proof.openingProps(opening, env, carriesChild)
	if openingProps == nil {
		return false
	}
	// JSX children, even different children, override a spread children prop.
	hasExplicitChild := false
	for _, childNode := range children {
		if hasExplicitJsxChild(childNode) {
			hasExplicitChild = true
			break
		}
	}
	if hasExplicitChild && !carriesChild {
		return false
	}
	if containers[nodeText(opening.TagName())] {
		return isChild(openingProps.values["children"])
	}
	return proof.component(opening, openingProps, depth+1)
}

// proveFrameChildForwarding: provider is nil for the TypeScript default `() => false`.
func proveFrameChildForwarding(opening *ast.Node, typeChecker *checker.Checker, provider providerContract) bool {
	if provider == nil {
		provider = func(tag *ast.Node, typeChecker *checker.Checker) bool { return false }
	}
	proof := newChildForwardingProof(typeChecker, provider)
	openingProps := proof.openingProps(opening, &environment{bindings: map[*ast.Node]value{}}, true)
	return openingProps != nil && proof.component(opening, openingProps, 0)
}

// nodeText is node.getText(): the text of a node of any source file of the program.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}
