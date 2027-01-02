package requestsql

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Request-input tracing shared by the page-size and offset rules: walks a computed value back to
// the request fields it reads and decides whether a cap is visible.

// schemaFieldInfo says whether a schema text caps a field, and whether the schema names the field at all.
type schemaFieldInfo struct {
	capped bool
	named  bool
}

// BoundStatus is the TS `BoundStatus` union.
type BoundStatus string

const (
	BoundStatusBounded   BoundStatus = "bounded"
	BoundStatusUnbounded BoundStatus = "unbounded"
	BoundStatusUnknown   BoundStatus = "unknown"
)

// TracedInputSource is the TS intersection `InputSource & Extra`.
type TracedInputSource[Extra any] struct {
	model.InputSource
	Extra Extra
}

const (
	maxAliasDepth           = 4
	maxSchemaDepth          = 3
	maxTrpcInitializerSteps = 2
	// A comparison against a literal this small is a lower-bound check such as `page < 1`.
	lowerBoundLiteral = 1
	trpcInput         = "input"
)

var (
	requestParameterDecorators = map[string]bool{"Query": true, "Body": true, "Param": true}
	requestInputMembers        = map[string]bool{"query": true, "body": true, "params": true}
	validatorMethods           = map[string]bool{"parse": true, "safeParse": true, "parseAsync": true, "safeParseAsync": true, "validate": true, "validateSync": true}
	valuePreservingFunctions   = map[string]bool{"Number": true, "parseInt": true, "parseFloat": true}
	valuePreservingMath        = map[string]bool{"max": true, "floor": true, "ceil": true, "round": true, "trunc": true, "abs": true}
	clampName                  = jsre.MustCompile(`clamp|Math\.min`, "i")
	// Validation text that caps a numeric field: zod, joi, yup and class-validator.
	// `Math.max(1, take)` is a lower bound, not a cap.
	maxConstraint = jsre.MustCompile(`(?<!\bMath)\.(?:max|lte|lt|maximum|less)\(|@Max\(|\.between\(|@Clamp`, "")
)

func isArithmeticOperator(kind ast.Kind) bool {
	switch kind {
	case ast.KindPlusToken, ast.KindMinusToken, ast.KindAsteriskToken, ast.KindSlashToken, ast.KindPercentToken,
		ast.KindBarBarToken, ast.KindQuestionQuestionToken, ast.KindAmpersandAmpersandToken:
		return true
	}
	return false
}

// ChainRoot ports chainRoot.
func ChainRoot(node *ast.Node) *ast.Node {
	current := callsyntax.SkipOuterExpressions(node)
	for ast.IsPropertyAccessExpression(current) || ast.IsElementAccessExpression(current) {
		current = callsyntax.SkipOuterExpressions(current.Expression())
	}
	return current
}

// LeafName returns nil when undefined.
func LeafName(node *ast.Node) *string {
	value := callsyntax.SkipOuterExpressions(node)
	var name string
	if ast.IsPropertyAccessExpression(value) {
		name = value.Name().Text()
	} else if ast.IsElementAccessExpression(value) && ast.IsStringLiteralLike(value.AsElementAccessExpression().ArgumentExpression) {
		name = value.AsElementAccessExpression().ArgumentExpression.Text()
	} else if ast.IsIdentifier(value) {
		name = value.Text()
	} else {
		return nil
	}
	return &name
}

// bindingFieldName returns nil when undefined.
func bindingFieldName(element *ast.Node) *string {
	name := element.PropertyNameOrName()
	if ast.IsIdentifier(name) {
		text := name.Text()
		return &text
	}
	return nil
}

func declaredNames(name *ast.Node) []*ast.Node {
	if ast.IsIdentifier(name) {
		return []*ast.Node{name}
	}
	names := []*ast.Node{}
	for _, element := range name.Elements() {
		if elementName := bindingElementName(element); elementName != nil {
			names = append(names, declaredNames(elementName)...)
		}
	}
	return names
}

// parameterDeclaring returns nil when undefined.
func parameterDeclaring(scope model.FunctionWithBody, identifier *ast.Node) *ast.Node {
	if securitybindings.BindingScopeOf(identifier) != scope {
		return nil
	}
	for _, parameter := range tsx.Parameters(scope) {
		for _, name := range declaredNames(parameter.Name()) {
			if name.Text() == identifier.Text() {
				return parameter
			}
		}
	}
	return nil
}

func localDeclarations(scope model.FunctionWithBody, target *ast.Node) []*ast.Node {
	ownerScope := securitybindings.BindingScopeOf(target)
	if ownerScope == nil {
		return []*ast.Node{}
	}
	found := []*ast.Node{}
	body := scope.Body()
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsVariableDeclaration(node) {
			for _, declared := range declaredNames(node.Name()) {
				if declared.Text() == target.Text() && securitybindings.BindingScopeOf(declared) == ownerScope {
					found = append(found, node)
					break
				}
			}
		}
		if node == body || !ast.IsFunctionLike(node) {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(body)
	return found
}

// bindingElementFor returns nil when undefined.
func bindingElementFor(declaration *ast.Node, name string) *ast.Node {
	if ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	var find func(pattern *ast.Node) *ast.Node
	find = func(pattern *ast.Node) *ast.Node {
		for _, element := range pattern.Elements() {
			elementName := bindingElementName(element)
			if elementName == nil {
				continue
			}
			if ast.IsIdentifier(elementName) && elementName.Text() == name {
				return element
			}
			if !ast.IsIdentifier(elementName) {
				if nested := find(elementName); nested != nil {
					return nested
				}
			}
		}
		return nil
	}
	return find(declaration.Name())
}

// isClampedByReassignment: a variable that is reassigned through a clamp is bounded wherever it is read.
func isClampedByReassignment(scope model.FunctionWithBody, name string) bool {
	clamped := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsBinaryExpression(node) {
			binary := node.AsBinaryExpression()
			if binary.OperatorToken.Kind == ast.KindEqualsToken && ast.IsIdentifier(binary.Left) &&
				binary.Left.Text() == name && clampName.Test(nodeText(binary.Right)) {
				clamped = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope.Body())
	return clamped
}

// TraceInputs walks the value an offset is computed from back to the function inputs it reads.
// `sourceOf(parameter, node)` says whether reading `node` off that parameter counts as an input;
// Math.min and clamp calls cut the walk, since what they wrap is bounded.
func TraceInputs[Extra any](value *ast.Node, scope model.FunctionWithBody, sourceOf model.InputSourceOf[Extra]) []TracedInputSource[Extra] {
	sources := []TracedInputSource[Extra]{}
	var visit func(node *ast.Node, depth int, fieldName *string, schema *ast.Node, tracedNodes []*ast.Node)
	visitReference := func(node *ast.Node, depth int, fieldName *string, schema *ast.Node, tracedNodes []*ast.Node) {
		chain := ChainRoot(node)
		var root *ast.Node
		if ast.IsIdentifier(chain) {
			root = chain
		} else if path := InputPath(node); path != nil {
			root = path.Root
		}
		if root == nil {
			return
		}
		name := fieldName
		if name == nil {
			name = LeafName(node)
		}
		if name == nil {
			name = inputKey(node)
		}
		nextNodes := append(append([]*ast.Node{}, tracedNodes...), node)
		parameter := parameterDeclaring(scope, root)
		if parameter != nil {
			if extra, source, ok := sourceOf(parameter, node); ok {
				sourceSchema := schema
				if sourceSchema == nil {
					sourceSchema = source.Schema
				}
				sources = append(sources, TracedInputSource[Extra]{
					InputSource: model.InputSource{Name: name, TracedNodes: nextNodes, Node: node, Schema: sourceSchema},
					Extra:       extra,
				})
			}
			return
		}
		if depth >= maxAliasDepth || isClampedByReassignment(scope, root.Text()) {
			return
		}
		for _, declaration := range localDeclarations(scope, root) {
			if declaration.Initializer() == nil {
				continue
			}
			nextFieldName := name
			if element := bindingElementFor(declaration, root.Text()); element != nil {
				nextFieldName = bindingFieldName(element)
			}
			visit(declaration.Initializer(), depth+1, nextFieldName, schema, nextNodes)
		}
	}
	visitCall := func(node *ast.Node, depth int, fieldName *string, schema *ast.Node, tracedNodes []*ast.Node) {
		callee := callsyntax.SkipOuterExpressions(node.Expression())
		text := nodeText(callee)
		if clampName.Test(text) {
			return
		}
		isValidator := ast.IsPropertyAccessExpression(callee) && validatorMethods[callee.Name().Text()]
		preservesValue := valuePreservingFunctions[text] ||
			(ast.IsPropertyAccessExpression(callee) && nodeText(callee.Expression()) == "Math" && valuePreservingMath[callee.Name().Text()])
		if !isValidator && !preservesValue {
			return
		}
		argumentSchema := schema
		if isValidator {
			argumentSchema = callee.Expression()
		}
		for _, argument := range tsx.Arguments(node) {
			visit(argument, depth, fieldName, argumentSchema, tracedNodes)
		}
	}
	visit = func(node *ast.Node, depth int, fieldName *string, schema *ast.Node, tracedNodes []*ast.Node) {
		current := callsyntax.SkipOuterExpressions(node)
		isReference := ast.IsIdentifier(current) || ast.IsPropertyAccessExpression(current) || ast.IsElementAccessExpression(current)
		if isReference || isInputRead(current) {
			visitReference(current, depth, fieldName, schema, tracedNodes)
		} else if ast.IsAwaitExpression(current) {
			visit(current.Expression(), depth, fieldName, schema, tracedNodes)
		} else if ast.IsCallExpression(current) {
			visitCall(current, depth, fieldName, schema, tracedNodes)
		} else if ast.IsBinaryExpression(current) && isArithmeticOperator(current.AsBinaryExpression().OperatorToken.Kind) {
			visit(current.AsBinaryExpression().Left, depth, fieldName, schema, tracedNodes)
			visit(current.AsBinaryExpression().Right, depth, fieldName, schema, tracedNodes)
		} else if ast.IsPrefixUnaryExpression(current) {
			visit(current.AsPrefixUnaryExpression().Operand, depth, fieldName, schema, tracedNodes)
		} else if ast.IsConditionalExpression(current) {
			visit(current.AsConditionalExpression().WhenTrue, depth, fieldName, schema, tracedNodes)
			visit(current.AsConditionalExpression().WhenFalse, depth, fieldName, schema, tracedNodes)
		}
	}
	visit(value, 0, nil, nil, nil)
	return sources
}

func isLowerBoundLiteral(node *ast.Node) bool {
	value := callsyntax.SkipOuterExpressions(node)
	if !ast.IsNumericLiteral(value) {
		return false
	}
	number, ok := jskit.ToNumber(value.Text())
	return ok && number <= lowerBoundLiteral
}

func isUpperBoundLiteral(node *ast.Node) bool {
	value := callsyntax.SkipOuterExpressions(node)
	if !ast.IsNumericLiteral(value) {
		return false
	}
	number, ok := jskit.ToNumber(value.Text())
	return ok && number > lowerBoundLiteral
}

func isAllowlistBound(call *ast.Node) bool {
	parent := tsx.Parent(call)
	if ast.IsConditionalExpression(parent) && tsx.Unreparse(parent.AsConditionalExpression().Condition) == call {
		return true
	}
	if ast.IsPrefixUnaryExpression(parent) && parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
		ast.IsIfStatement(tsx.Parent(parent)) && tsx.Unreparse(tsx.Parent(parent).Expression()) == parent {
		return terminatesBranch(tsx.Parent(parent).AsIfStatement().ThenStatement)
	}
	if ast.IsIfStatement(parent) && tsx.Unreparse(parent.Expression()) == call && parent.AsIfStatement().ElseStatement != nil {
		return terminatesBranch(parent.AsIfStatement().ElseStatement)
	}
	return false
}

type tracedSubjectMatcher struct {
	localNames    map[string]bool
	localSymbols  map[*ast.Symbol]bool
	memberTexts   map[string]bool
	memberSymbols map[*ast.Symbol]bool
}

func buildSubjectMatcher(source model.InputSource, context *rule.Context) tracedSubjectMatcher {
	matcher := tracedSubjectMatcher{
		localNames:    map[string]bool{},
		localSymbols:  map[*ast.Symbol]bool{},
		memberTexts:   map[string]bool{},
		memberSymbols: map[*ast.Symbol]bool{},
	}
	tracedNodes := source.TracedNodes
	if tracedNodes == nil {
		tracedNodes = []*ast.Node{source.Node}
	}
	for _, node := range tracedNodes {
		current := callsyntax.SkipOuterExpressions(node)
		if ast.IsIdentifier(current) {
			matcher.localNames[current.Text()] = true
			if symbol := context.Checker.GetSymbolAtLocation(current); symbol != nil {
				matcher.localSymbols[symbol] = true
			}
			continue
		}
		if !ast.IsPropertyAccessExpression(current) && !ast.IsElementAccessExpression(current) {
			continue
		}
		matcher.memberTexts[nodeText(current)] = true
		if !ast.IsPropertyAccessExpression(current) {
			continue
		}
		if symbol := context.Checker.GetSymbolAtLocation(current.Name()); symbol != nil {
			matcher.memberSymbols[symbol] = true
		}
	}
	return matcher
}

func matchesTracedSubject(node *ast.Node, matcher tracedSubjectMatcher, context *rule.Context) bool {
	subject := callsyntax.SkipOuterExpressions(node)
	if ast.IsIdentifier(subject) {
		if symbol := context.Checker.GetSymbolAtLocation(subject); symbol != nil {
			return matcher.localSymbols[symbol]
		}
		return matcher.localNames[subject.Text()]
	}
	if ast.IsPropertyAccessExpression(subject) {
		if matcher.memberTexts[nodeText(subject)] {
			return true
		}
		symbol := context.Checker.GetSymbolAtLocation(subject.Name())
		return symbol != nil && matcher.memberSymbols[symbol]
	}
	return ast.IsElementAccessExpression(subject) && matcher.memberTexts[nodeText(subject)]
}

func isNumericAllowlistCheck(node *ast.Node, matcher tracedSubjectMatcher, context *rule.Context) bool {
	if !ast.IsCallExpression(node) || len(tsx.Arguments(node)) != 1 {
		return false
	}
	callee := callsyntax.SkipOuterExpressions(node.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "includes" {
		return false
	}
	receiver := callsyntax.SkipOuterExpressions(callee.Expression())
	if !ast.IsArrayLiteralExpression(receiver) || len(receiver.Elements()) == 0 {
		return false
	}
	for _, element := range receiver.Elements() {
		if !ast.IsNumericLiteral(callsyntax.SkipOuterExpressions(element)) {
			return false
		}
	}
	return isAllowlistBound(node) && matchesTracedSubject(tsx.Arguments(node)[0], matcher, context)
}

func hasUpperBoundComparison(node *ast.Node, matcher tracedSubjectMatcher, context *rule.Context) bool {
	binary := node.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if isUpperBoundOperator(operator) {
		return (matchesTracedSubject(binary.Left, matcher, context) && !isLowerBoundLiteral(binary.Right)) ||
			(matchesTracedSubject(binary.Right, matcher, context) && isUpperBoundLiteral(binary.Left))
	}
	if isLowerBoundOperator(operator) {
		return (matchesTracedSubject(binary.Right, matcher, context) && !isLowerBoundLiteral(binary.Left)) ||
			(matchesTracedSubject(binary.Left, matcher, context) && isUpperBoundLiteral(binary.Right))
	}
	return false
}

// isComparedToUpperLimit: `if (page > MAX_PAGE) ...`, `page <= 100`, or `[10, 25, 50].includes(page) ? page : 10`:
// the traced field is compared against an upper limit or allowlist.
func isComparedToUpperLimit(scope model.FunctionWithBody, source model.InputSource, context *rule.Context) bool {
	matcher := buildSubjectMatcher(source, context)
	if len(matcher.localNames) == 0 && len(matcher.memberTexts) == 0 {
		return false
	}
	compared := false
	body := scope.Body()
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if compared {
			return
		}
		if ast.IsBinaryExpression(node) && hasUpperBoundComparison(node, matcher, context) {
			compared = true
		} else if isNumericAllowlistCheck(node, matcher, context) {
			compared = true
		}
		if node == body || !ast.IsFunctionLike(node) {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(body)
	return compared
}

func declaresMaxFor(root *ast.Node, name *string) schemaFieldInfo {
	info := schemaFieldInfo{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		isField := false
		if ast.IsPropertyAssignment(node) || ast.IsPropertyDeclaration(node) || ast.IsPropertySignatureDeclaration(node) {
			fieldName, hasName := perfanalysis.PropertyName(node)
			if name == nil {
				isField = !hasName
			} else {
				isField = hasName && fieldName == *name
			}
		}
		if isField {
			info.named = true
			if maxConstraint.Test(nodeText(node)) {
				info.capped = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return info
}

// schemaDeclarations: a schema named by a reference is read from its declaration; an inline schema is read as written.
func schemaDeclarations(schema *ast.Node, context *rule.Context) []*ast.Node {
	value := callsyntax.SkipOuterExpressions(schema)
	if !ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value) {
		return []*ast.Node{value}
	}
	return perfanalysis.SymbolDeclarations(value, context.Checker)
}

// schemaFields: the declaration of a schema and of the schemas it is built from, such as `base.extend({ ... })`.
func schemaFields(schema *ast.Node, name *string, context *rule.Context, depth int) []schemaFieldInfo {
	fields := []schemaFieldInfo{}
	for _, declaration := range schemaDeclarations(schema, context) {
		fields = append(fields, declaresMaxFor(declaration, name))
		var base *ast.Node
		if ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil {
			base = leftmostReference(declaration.Initializer())
		}
		if base != nil && depth < maxSchemaDepth {
			fields = append(fields, schemaFields(base, name, context, depth+1)...)
		}
	}
	return fields
}

// leftmostReference returns nil when undefined.
func leftmostReference(expression *ast.Node) *ast.Node {
	current := callsyntax.SkipOuterExpressions(expression)
	for ast.IsCallExpression(current) || ast.IsPropertyAccessExpression(current) {
		current = callsyntax.SkipOuterExpressions(current.Expression())
	}
	if ast.IsIdentifier(current) {
		return current
	}
	return nil
}

// BoundOf: 'bounded' when a limit is visible, 'unknown' when the input is validated by a schema this scan
// cannot read, otherwise 'unbounded'.
func BoundOf(source model.InputSource, scope model.FunctionWithBody, context *rule.Context) BoundStatus {
	if isComparedToUpperLimit(scope, source, context) {
		return BoundStatusBounded
	}
	if declaresMaxFor(ast.GetSourceFileOfNode(source.Node).AsNode(), source.Name).capped {
		return BoundStatusBounded
	}
	if ast.IsPropertyAccessExpression(source.Node) && declaresMaxConstraint(source.Node.Name(), context) {
		return BoundStatusBounded
	}
	if source.Schema == nil {
		return BoundStatusUnbounded
	}
	fields := schemaFields(source.Schema, source.Name, context, 0)
	for _, field := range fields {
		if field.capped {
			return BoundStatusBounded
		}
	}
	for _, field := range fields {
		if field.named {
			return BoundStatusUnbounded
		}
	}
	return BoundStatusUnknown
}

// declaresMaxConstraint reports whether a declaration of the member states a maximum.
func declaresMaxConstraint(member *ast.Node, context *rule.Context) bool {
	symbol := context.Checker.GetSymbolAtLocation(member)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if maxConstraint.Test(nodeText(declaration)) {
			return true
		}
	}
	return false
}

func hasRequestDecorator(parameter *ast.Node) bool {
	modifiers := parameter.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if !ast.IsDecorator(modifier) {
			continue
		}
		decoratorExpression := modifier.AsDecorator().Expression
		if ast.IsCallExpression(decoratorExpression) && ast.IsIdentifier(decoratorExpression.Expression()) &&
			requestParameterDecorators[decoratorExpression.Expression().Text()] {
			return true
		}
	}
	return false
}

// trpcInputSchema: `procedure.input(schema).query(({ input }) => ...)`: the schema that validates the resolver's
// input. Nil when undefined.
func trpcInputSchema(handler model.FunctionWithBody) *ast.Node {
	var node *ast.Node
	if parent := tsx.Parent(handler); ast.IsCallExpression(parent) {
		node = parent.Expression()
	}
	for node != nil {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) &&
			node.Expression().Name().Text() == "input" {
			if callArguments := tsx.Arguments(node); len(callArguments) > 0 {
				return callArguments[0]
			}
			return nil
		}
		if !ast.IsCallExpression(node) && !ast.IsPropertyAccessExpression(node) {
			return nil
		}
		node = node.Expression()
	}
	return nil
}

type memberCallResult struct {
	receiver *ast.Node
	args     []*ast.Node
}

// memberCall returns nil when undefined.
func memberCall(value *ast.Node, name string) *memberCallResult {
	if value == nil || !ast.IsCallExpression(value) || ast.IsOptionalChain(value) {
		return nil
	}
	member := value.Expression()
	if !ast.IsPropertyAccessExpression(member) || member.Name().Text() != name {
		return nil
	}
	return &memberCallResult{receiver: member.Expression(), args: tsx.Arguments(value)}
}

func trpcMiddlewarePreservesInput(expression *ast.Node, receiver *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	value := expression
	if ast.IsIdentifier(expression) {
		value = perfanalysis.InitializerOf(expression, typeChecker)
	}
	factory := memberCall(value, "middleware")
	if factory != nil &&
		(len(factory.args) != 1 || perfanalysis.ResolvedSymbol(receiver, typeChecker) == nil ||
			perfanalysis.ResolvedSymbol(factory.receiver, typeChecker) != perfanalysis.ResolvedSymbol(receiver, typeChecker)) {
		return false
	}
	handler := value
	if factory != nil && len(factory.args) > 0 {
		handler = factory.args[0]
	}
	if handler == nil || !requestsources.IsFunctionLikeDeclaration(handler) || handler.Body() == nil ||
		len(tsx.Parameters(handler)) != 1 {
		return false
	}
	parameter := tsx.Parameters(handler)[0].Name()
	if ast.IsIdentifier(parameter) {
		if ast.IsBlock(handler.Body()) {
			return false
		}
		call := memberCall(handler.Body(), "next")
		if call == nil || len(call.args) > 0 {
			return false
		}
		symbol := perfanalysis.ResolvedSymbol(parameter, typeChecker)
		return symbol != nil && perfanalysis.ResolvedSymbol(call.receiver, typeChecker) == symbol
	}
	if !ast.IsObjectBindingPattern(parameter) {
		return false
	}
	var next, currentContext *ast.Node
	for _, element := range parameter.Elements() {
		if field := bindingFieldName(element); field != nil && *field == "next" && next == nil {
			next = element
		}
		if field := bindingFieldName(element); field != nil && *field == "ctx" && currentContext == nil {
			currentContext = element
		}
	}
	if next == nil || !ast.IsIdentifier(next.Name()) {
		return false
	}
	for _, element := range parameter.Elements() {
		field := bindingFieldName(element)
		allowedField := field != nil && (*field == "ctx" || *field == "next" || *field == "path" || *field == "type" || *field == "signal")
		if element.AsBindingElement().DotDotDotToken != nil || element.Initializer() != nil || !ast.IsIdentifier(element.Name()) || !allowedField {
			return false
		}
	}
	if currentContext != nil && ast.IsIdentifier(currentContext.Name()) {
		for _, reference := range coresyntaxast.ReferencesOf(currentContext.Name(), handler.Body(), typeChecker) {
			parent := tsx.Parent(reference)
			if ast.IsSpreadAssignment(parent) {
				continue
			}
			if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != reference ||
				parent.Name().Text() == "req" || parent.Name().Text() == "request" {
				return false
			}
		}
	}
	calls := coresyntaxast.ReferencesOf(next.Name(), handler.Body(), typeChecker)
	if len(calls) == 0 {
		return false
	}
	for _, reference := range calls {
		call := tsx.Parent(reference)
		if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != reference || len(tsx.Arguments(call)) > 1 {
			return false
		}
		var options *ast.Node
		if callArguments := tsx.Arguments(call); len(callArguments) > 0 {
			options = callArguments[0]
		}
		if options == nil {
			continue
		}
		if !ast.IsObjectLiteralExpression(options) {
			return false
		}
		for _, option := range options.Properties() {
			if name, ok := perfanalysis.PropertyName(option); !ast.IsPropertyAssignment(option) || !ok || name != "ctx" {
				return false
			}
		}
	}
	return true
}

func isTrpcProcedure(value *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	var binding *ast.Node
	if ast.IsIdentifier(value) {
		if symbol := perfanalysis.ResolvedSymbol(value, typeChecker); symbol != nil {
			binding = symbol.ValueDeclaration
		}
	}
	var initial *ast.Node
	if binding != nil && ast.IsVariableDeclaration(binding) && coresyntaxast.IsConstDeclaration(binding) {
		initial = sharedmisc.UnwrapExpression(binding.Initializer())
	}
	procedure := value
	if initial != nil && ast.IsPropertyAccessExpression(initial) && initial.Name().Text() == "procedure" {
		procedure = initial
	} else if ast.IsIdentifier(value) {
		procedure = perfanalysis.InitializerOf(value, typeChecker)
	}
	middleware := memberCall(procedure, "use")
	base := procedure
	if middleware != nil {
		base = middleware.receiver
	}
	if base == nil || !ast.IsPropertyAccessExpression(base) || base.Name().Text() != "procedure" {
		return false
	}
	if middleware != nil && (len(middleware.args) != 1 || !trpcMiddlewarePreservesInput(middleware.args[0], base.Expression(), context)) {
		return false
	}
	instance := base.Expression()
	if ast.IsIdentifier(base.Expression()) {
		instance = perfanalysis.InitializerOf(base.Expression(), typeChecker)
	}
	var initializer *ast.Node
	if create := memberCall(instance, "create"); create != nil {
		initializer = create.receiver
	}
	for step := 0; initializer != nil && step < maxTrpcInitializerSteps; step++ {
		builder := memberCall(initializer, "context")
		if builder == nil {
			builder = memberCall(initializer, "meta")
		}
		if builder == nil {
			break
		}
		initializer = builder.receiver
	}
	var factory *model.ModuleBinding
	if initializer != nil {
		factory = coresyntaxast.ResolveImportedBinding(initializer, typeChecker, nil)
	}
	return factory != nil && factory.Module == "@trpc/server" && factory.Exported != nil && *factory.Exported == "initTRPC"
}

// zodArgument returns nil when undefined.
func zodArgument(value *ast.Node, name string, context *rule.Context) *ast.Node {
	member := memberCall(value, name)
	if member == nil || len(member.args) != 1 {
		return nil
	}
	factory := coresyntaxast.ResolveImportedBinding(member.receiver, context.Checker, nil)
	if factory != nil && factory.Module == "zod" && factory.Exported != nil && *factory.Exported == "z" {
		return member.args[0]
	}
	return nil
}

// IsUnboundedTrpcArray: source-only tRPC projects can lose their inferred handler input type. Recover only a direct
// destructured field of an imported or inline Zod object whose array is written without a bound.
func IsUnboundedTrpcArray(collection *ast.Node, context *rule.Context) bool {
	_, ok := resolveTrpcArray(collection, false, context)
	return ok
}

// UnboundedTrpcObjectFields also requires one direct use of both bindings and
// an inline object item, so the write proof can rely on the schema fields.
func UnboundedTrpcObjectFields(collection *ast.Node, context *rule.Context) map[string]*ast.Node {
	fields, ok := resolveTrpcArray(collection, true, context)
	if !ok {
		return nil
	}
	return fields
}

func directTrpcBinding(use *ast.Node, context *rule.Context) (*ast.Node, *ast.Symbol) {
	if use == nil || !ast.IsIdentifier(use) {
		return nil, nil
	}
	symbol := perfanalysis.ResolvedSymbol(use, context.Checker)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsBindingElement(symbol.ValueDeclaration) {
		return nil, nil
	}
	field := symbol.ValueDeclaration
	if field.AsBindingElement().DotDotDotToken != nil || field.Initializer() != nil ||
		!ast.IsObjectBindingPattern(tsx.Parent(field)) || !ast.IsIdentifier(field.PropertyNameOrName()) {
		return nil, nil
	}
	return field, symbol
}

func resolveTrpcArray(collection *ast.Node, requireObject bool, context *rule.Context) (map[string]*ast.Node, bool) {
	typeChecker := context.Checker
	field, collectionBinding := directTrpcBinding(collection, context)
	if field == nil {
		return nil, false
	}
	fieldName := field.PropertyNameOrName().Text()
	local := tsx.Parent(tsx.Parent(field))
	if !ast.IsVariableDeclaration(local) || !coresyntaxast.IsConstDeclaration(local) {
		return nil, false
	}
	input := sharedmisc.UnwrapExpression(local.Initializer())
	origin, inputBinding := directTrpcBinding(input, context)
	if origin == nil || origin.PropertyNameOrName().Text() != trpcInput {
		return nil, false
	}
	parameter := tsx.Parent(tsx.Parent(origin))
	handler := tsx.Parent(parameter)
	if !ast.IsParameterDeclaration(parameter) || !requestsources.IsFunctionLikeDeclaration(handler) || tsx.Parameters(handler)[0] != parameter {
		return nil, false
	}
	resolver := memberCall(tsx.Parent(handler), "mutation")
	if resolver == nil {
		resolver = memberCall(tsx.Parent(handler), "query")
	}
	if resolver == nil || len(resolver.args) != 1 || resolver.args[0] != handler {
		return nil, false
	}
	inputSource := resolver.receiver
	if output := memberCall(resolver.receiver, "output"); output != nil {
		inputSource = output.receiver
	}
	inputCall := memberCall(inputSource, trpcInput)
	if inputCall == nil || len(inputCall.args) != 1 || !isTrpcProcedure(inputCall.receiver, context) {
		return nil, false
	}
	var fields map[string]*ast.Node
	if requireObject {
		if input != local.Initializer() || parameter.Initializer() != nil || len(tsx.Parameters(handler)) != 1 ||
			coresyntaxast.EnclosingFunction(collection) != handler ||
			!soleInputUse(field, collection, handler, context) || !soleInputUse(origin, input, handler, context) {
			return nil, false
		}
		fields = TrpcArrayFields(handler, fieldName, context)
		if fields == nil {
			return nil, false
		}
	} else if !trpcArraySchema(inputCall.args[0], fieldName, context) {
		return nil, false
	}
	return fields, !hasTrpcLengthGuard(collection, handler, context) &&
		!collections.WrittenBindings(handler, typeChecker).Aliases.Has(collection.Text()) &&
		!collections.MayChangeBefore(inputBinding, handler, collection.Pos(), typeChecker) &&
		!collections.MayChangeBefore(collectionBinding, handler, collection.Pos(), typeChecker)
}

func trpcArraySchema(value *ast.Node, fieldName string, context *rule.Context) bool {
	schema := sharedmisc.UnwrapExpression(value)
	definition := schema
	if ast.IsIdentifier(schema) {
		definition = perfanalysis.InitializerOf(schema, context.Checker)
	}
	shape := zodArgument(definition, "object", context)
	if shape == nil || !ast.IsObjectLiteralExpression(shape) {
		return false
	}
	property, unknown := coresyntaxast.EffectiveProperty(shape, fieldName, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown || !ast.IsPropertyAssignment(property) {
		return false
	}
	return zodArgument(property.Initializer(), "array", context) != nil
}

func isTrpcInput(handler model.FunctionWithBody, parameter *ast.Node, node *ast.Node) bool {
	handlerParameters := tsx.Parameters(handler)
	if len(handlerParameters) == 0 || parameter != handlerParameters[0] {
		return false
	}
	pattern := parameter.Name()
	root := ChainRoot(node)
	if !ast.IsObjectBindingPattern(pattern) || !ast.IsIdentifier(root) || root.Text() != trpcInput {
		return false
	}
	for _, element := range pattern.Elements() {
		if ast.IsIdentifier(element.Name()) && element.Name().Text() == trpcInput {
			return true
		}
	}
	return false
}

// RequestInputOf ports requestInputOf (InputSourceOf with the default Extra of object).
func RequestInputOf(handler model.FunctionWithBody) model.InputSourceOf[struct{}] {
	return func(parameter *ast.Node, node *ast.Node) (struct{}, model.InputSchema, bool) {
		if hasRequestDecorator(parameter) {
			return struct{}{}, model.InputSchema{}, true
		}
		if isTrpcInput(handler, parameter, node) {
			return struct{}{}, model.InputSchema{Schema: trpcInputSchema(handler)}, true
		}
		if IsFrameworkRequestInput(handler, parameter, node) {
			return struct{}{}, model.InputSchema{}, true
		}
		handlerParameters := tsx.Parameters(handler)
		name, _ := requestsources.ParameterName(parameter)
		isRequestObject := len(handlerParameters) > 0 && parameter == handlerParameters[0] && (name == "req" || name == "request")
		if !isRequestObject {
			return struct{}{}, model.InputSchema{}, false
		}
		member := callsyntax.SkipOuterExpressions(node)
		if ast.IsPropertyAccessExpression(member) && requestInputMembers[memberAfterRoot(member)] {
			return struct{}{}, model.InputSchema{}, true
		}
		return struct{}{}, model.InputSchema{}, false
	}
}

// memberAfterRoot: `req.query.page` -> 'query'.
func memberAfterRoot(access *ast.Node) string {
	current := access
	// A cast or `!` on an inner step, as in `(req.query as Page).page`, still reads the same request member.
	for inner := callsyntax.SkipOuterExpressions(current.Expression()); ast.IsPropertyAccessExpression(inner); inner = callsyntax.SkipOuterExpressions(current.Expression()) {
		current = inner
	}
	return current.Name().Text()
}
