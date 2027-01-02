// Proof that a value is a request field used as the client sent it: read from the body or query, not converted by a
// call and not examined before the sink. The taint trace also follows helpers and checks that may clear a value, so it
// is not enough to show a hidden finding.
package injectionrequestforgery

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// DirectRead says which request values count and which uses of one before the sink leave it unchecked.
type DirectRead struct {
	// RouteParams also accepts path parameters.
	RouteParams bool
	// SubstringTests treats `.includes` and `.indexOf` on the value as no check, which holds where they cannot limit it.
	SubstringTests bool
}

const maxDirectDepth = 6

var keepingMethods = jskit.SetOf("substring", "slice", "substr", "trim", "toString", "toLowerCase", "toUpperCase")
var wholeTextMethods = jskit.SetOf("trim", "toString", "toLowerCase", "toUpperCase")
var textFunctions = []string{"String", "decodeURIComponent", "decodeURI"}
var requestValueDecorators = jskit.SetOf("Query", "Body")

type directReader struct {
	valueUses
	options DirectRead
	visited map[*ast.Node]bool
}

func newDirectReader(context *model.SecurityRuleContext, options DirectRead) *directReader {
	return &directReader{
		valueUses: valueUses{context: context, substringTests: options.SubstringTests, anyCall: true},
		options:   options, visited: map[*ast.Node]bool{},
	}
}

// DirectRequestValue reports whether `expression` can hold an unconverted request field that nothing in the function
// around `sink` examines.
func DirectRequestValue(expression, sink *ast.Node, context *model.SecurityRuleContext, options DirectRead) bool {
	reader := newDirectReader(context, options)
	return reader.value(expression, 0) && !reader.isExamined(sink) && !reader.isCheckedEarlier()
}

// DirectRequestText reports whether request fields are written into the text `expression` builds.
func DirectRequestText(expression, sink *ast.Node, context *model.SecurityRuleContext, options DirectRead) bool {
	return directText(expression, sink, context, options, 0)
}

func directText(expression, sink *ast.Node, context *model.SecurityRuleContext, options DirectRead, depth int) bool {
	node := securitybindings.StripExpression(expression)
	if node == nil || depth > maxDirectDepth {
		return false
	}
	switch {
	case ast.IsIdentifier(node):
		return slices.ContainsFunc(textParts(node, context.Checker), func(part *ast.Node) bool {
			return directText(part, sink, context, options, depth+1)
		})
	case ast.IsTemplateExpression(node):
		return slices.ContainsFunc(node.AsTemplateExpression().TemplateSpans.Nodes, func(span *ast.Node) bool {
			part := span.AsTemplateSpan().Expression
			return DirectRequestValue(part, sink, context, options) || directText(part, sink, context, options, depth+1)
		})
	case ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken:
		return directText(node.AsBinaryExpression().Right, sink, context, options, depth+1)
	case ast.IsBinaryExpression(node) && (node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken ||
		node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusEqualsToken):
		binary := node.AsBinaryExpression()
		return slices.ContainsFunc([]*ast.Node{binary.Left, binary.Right}, func(operand *ast.Node) bool {
			return DirectRequestValue(operand, sink, context, options) || directText(operand, sink, context, options, depth+1)
		})
	}
	return false
}

// textParts are the texts a variable is built from: its initializer and what `+=` or `text = text + ...` appends. None
// when another assignment may replace the text.
func textParts(variable *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	declaration := astkit.ValueDeclaration(variable, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	initial := securitybindings.StripExpression(declaration.Initializer())
	// Looking for the writes reads the whole file, so a variable that never held text ends here.
	if !ast.IsStringLiteralLike(initial) && !ast.IsTemplateExpression(initial) && !ast.IsBinaryExpression(initial) {
		return nil
	}
	parts := []*ast.Node{initial}
	if secmisc.ConstantDeclaration(variable, typeChecker) != nil {
		return parts
	}
	for _, write := range writesTo(declaration, typeChecker) {
		if write.operator != ast.KindPlusEqualsToken && !extendsText(write.value, declaration, typeChecker) {
			return nil
		}
		// A text appended bare is still written into the variable, as an operand of `+` is.
		parts = append(parts, tsx.Parent(write.value))
	}
	return parts
}

// extendsText: `text + ' AND ...'` assigned back to `text`.
func extendsText(value, declaration *ast.Node, typeChecker *checker.Checker) bool {
	node := securitybindings.StripExpression(value)
	if node == nil || !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindPlusToken {
		return false
	}
	for ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		node = securitybindings.StripExpression(node.AsBinaryExpression().Left)
	}
	return ast.IsIdentifier(node) && astkit.ValueDeclaration(node, typeChecker) == declaration
}

func (reader *directReader) value(expression *ast.Node, depth int) bool {
	node := securitybindings.StripExpression(expression)
	if node == nil || depth > maxDirectDepth {
		return false
	}
	switch {
	case ast.IsConditionalExpression(node):
		conditional := node.AsConditionalExpression()
		whenTrue := reader.value(conditional.WhenTrue, depth+1)
		return reader.value(conditional.WhenFalse, depth+1) || whenTrue
	case ast.IsBinaryExpression(node):
		binary := node.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if operator != ast.KindBarBarToken && operator != ast.KindQuestionQuestionToken {
			return false
		}
		left := reader.value(binary.Left, depth+1)
		return reader.value(binary.Right, depth+1) || left
	case ast.IsCallExpression(node):
		if callee := securitybindings.StripExpression(node.Expression()); ast.IsPropertyAccessExpression(callee) {
			return wholeTextMethods[callee.Name().Text()] && reader.value(callee.Expression(), depth+1)
		}
		return slices.ContainsFunc(textFunctions, func(name string) bool { return isGlobalCall(node, name, reader.context.Checker) }) &&
			reader.value(astkit.Argument(node, 0), depth+1)
	case ast.IsIdentifier(node):
		return reader.identifier(node, depth)
	case ast.IsPropertyAccessExpression(node), ast.IsElementAccessExpression(node):
		return (reader.isRequestField(node) || reader.isParsedField(node, depth)) && reader.keep(node)
	}
	return false
}

// keep records a proven read. A value typed as a number, a boolean, a fixed set of strings or a string pattern cannot
// carry other text, and a branded string was checked where it got its brand.
func (reader *directReader) keep(node *ast.Node) bool {
	valueType := reader.context.Checker.GetTypeAtLocation(node)
	members := []*checker.Type{valueType}
	if valueType.Flags()&checker.TypeFlagsUnion != 0 {
		members = valueType.Types()
	}
	closed := checker.TypeFlagsNumberLike | checker.TypeFlagsBooleanLike | checker.TypeFlagsStringLiteral |
		checker.TypeFlagsEnumLike | checker.TypeFlagsTemplateLiteral | checker.TypeFlagsIntersection
	for _, member := range members {
		if member.Flags()&closed != 0 {
			return false
		}
	}
	if reader.context.Taint.Trace(node, model.SinkKindRedirect, nil) == nil {
		return false
	}
	reader.read = append(reader.read, node)
	return true
}

func (reader *directReader) identifier(node *ast.Node, depth int) bool {
	typeChecker := reader.context.Checker
	declaration := astkit.ValueDeclaration(node, typeChecker)
	if declaration == nil || reader.visited[declaration] {
		return false
	}
	if ast.IsParameterDeclaration(declaration) {
		return isDecoratedRequestText(declaration, reader.options.RouteParams, typeChecker) && reader.keep(node)
	}
	if ast.IsBindingElement(declaration) {
		return reader.isRequestField(node) && len(writesTo(declaration, typeChecker)) == 0 && reader.keep(node)
	}
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	reader.visited[declaration] = true
	defer delete(reader.visited, declaration)
	direct := false
	if initializer := declaration.Initializer(); initializer != nil {
		direct = reader.value(initializer, depth+1)
		// Looking for the writes reads the whole file, so a value that is no request text ends here.
		if !direct && !ast.IsStringLiteralLike(securitybindings.StripExpression(initializer)) {
			return false
		}
	}
	if secmisc.ConstantDeclaration(node, typeChecker) != nil {
		if direct {
			reader.read = append(reader.read, node)
		}
		return direct
	}
	for _, write := range writesTo(declaration, typeChecker) {
		value := write.value
		if write.operator != ast.KindEqualsToken {
			return false
		}
		if keepsSelf(value, declaration, typeChecker, 0) {
			continue
		}
		// Any other assignment may replace the request value with a checked one.
		if !reader.value(value, depth+1) {
			if !ast.IsStringLiteralLike(securitybindings.StripExpression(value)) {
				return false
			}
			continue
		}
		direct = true
	}
	if direct {
		reader.read = append(reader.read, node)
	}
	return direct
}

// variableWrite is one assignment. The operator is KindUnknown for a write with no value of its own, as in
// `({ text } = read())` or `text++`.
type variableWrite struct {
	operator ast.Kind
	value    *ast.Node
}

// writesTo lists the assignments to a variable, parameter or destructured name after its declaration.
func writesTo(declaration *ast.Node, typeChecker *checker.Checker) (writes []variableWrite) {
	symbol := typeChecker.GetSymbolAtLocation(declaration.Name())
	name := declaration.Name().Text()
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) && node != declaration.Name() && node.Text() == name && ast.IsAssignmentTarget(node) && isSameVariable(node, symbol, typeChecker) {
			write := variableWrite{operator: ast.KindUnknown}
			if parent := tsx.Parent(node); ast.IsBinaryExpression(parent) {
				write = variableWrite{operator: parent.AsBinaryExpression().OperatorToken.Kind, value: parent.AsBinaryExpression().Right}
			}
			writes = append(writes, write)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(ast.GetSourceFileOfNode(declaration).AsNode())
	return writes
}

func isSameVariable(name *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	if parent := tsx.Parent(name); ast.IsShorthandPropertyAssignment(parent) {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent) == symbol
	}
	return typeChecker.GetSymbolAtLocation(name) == symbol
}

// keepsSelf: `value = value.slice(0, 200)` and conditionals over such forms.
func keepsSelf(expression, declaration *ast.Node, typeChecker *checker.Checker, depth int) bool {
	node := securitybindings.StripExpression(expression)
	if node == nil || depth > maxDirectDepth {
		return false
	}
	if ast.IsIdentifier(node) {
		return astkit.ValueDeclaration(node, typeChecker) == declaration
	}
	if ast.IsConditionalExpression(node) {
		conditional := node.AsConditionalExpression()
		return keepsSelf(conditional.WhenTrue, declaration, typeChecker, depth+1) &&
			keepsSelf(conditional.WhenFalse, declaration, typeChecker, depth+1)
	}
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := securitybindings.StripExpression(node.Expression())
	return ast.IsPropertyAccessExpression(callee) && keepingMethods[callee.Name().Text()] &&
		keepsSelf(callee.Expression(), declaration, typeChecker, depth+1)
}

// requestPath is where an access chain starts and the property names read from there, through const aliases and
// destructuring: `req.body.name` is the parameter `req` and `body`, `name`.
type requestPath struct {
	root  *ast.Node
	names []string
}

func (path requestPath) field(name string) requestPath {
	return requestPath{root: path.root, names: append(slices.Clone(path.names), name)}
}

// inRequest is the path below the request itself: `body`, `name`.
func (path requestPath) inRequest() []string {
	if len(path.names) > 0 && (path.names[0] == "req" || path.names[0] == "request") {
		return path.names[1:]
	}
	return path.names
}

func requestPathOf(expression *ast.Node, typeChecker *checker.Checker, depth int) (path requestPath, ok bool) {
	node := securitybindings.StripExpression(expression)
	if node == nil || depth > maxDirectDepth {
		return path, false
	}
	if ast.IsPropertyAccessExpression(node) {
		path, ok = requestPathOf(node.Expression(), typeChecker, depth+1)
		return path.field(node.Name().Text()), ok
	}
	if ast.IsElementAccessExpression(node) {
		key := node.AsElementAccessExpression().ArgumentExpression
		if !ast.IsStringLiteralLike(key) {
			return path, false
		}
		path, ok = requestPathOf(node.Expression(), typeChecker, depth+1)
		return path.field(key.Text()), ok
	}
	if !ast.IsIdentifier(node) {
		return path, false
	}
	declaration := astkit.ValueDeclaration(node, typeChecker)
	if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) {
		declaration = nil
		if symbol := typeChecker.GetShorthandAssignmentValueSymbol(parent); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
	}
	return declaredPath(declaration, typeChecker, depth)
}

func declaredPath(declaration *ast.Node, typeChecker *checker.Checker, depth int) (path requestPath, ok bool) {
	switch {
	case declaration == nil || depth > maxDirectDepth:
		return path, false
	case ast.IsParameterDeclaration(declaration):
		return requestPath{root: declaration}, true
	case ast.IsVariableDeclaration(declaration):
		if !coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) && !ast.IsObjectBindingPattern(declaration.Name()) {
			return path, false
		}
		return requestPathOf(declaration.Initializer(), typeChecker, depth+1)
	case !ast.IsBindingElement(declaration) || !ast.IsObjectBindingPattern(tsx.Parent(declaration)):
		return path, false
	}
	if declaration.AsBindingElement().DotDotDotToken != nil {
		return declaredPath(tsx.Parent(tsx.Parent(declaration)), typeChecker, depth+1)
	}
	key := declaration.PropertyNameOrName()
	field, isStatic := coresyntaxast.StaticPropertyName(key, nil)
	if !isStatic {
		return path, false
	}
	path, ok = declaredPath(tsx.Parent(tsx.Parent(declaration)), typeChecker, depth+1)
	return path.field(field), ok
}

// isRequestField: `req.body.x`, `ctx.request.query.x` or `{ query }` followed by `query.x`.
func (reader *directReader) isRequestField(node *ast.Node) bool {
	path, ok := requestPathOf(node, reader.context.Checker, 0)
	names := path.inRequest()
	if !ok || len(names) < 2 {
		return false
	}
	return names[0] == "body" || names[0] == "query" || (reader.options.RouteParams && names[0] == "params")
}

// isParsedField: a field of `const state = JSON.parse(query.state)`. Parsing keeps the client's strings.
func (reader *directReader) isParsedField(node *ast.Node, depth int) bool {
	root := securitybindings.StripExpression(node)
	for ast.IsPropertyAccessExpression(root) {
		root = securitybindings.StripExpression(root.Expression())
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	declaration := secmisc.ConstantDeclaration(root, reader.context.Checker)
	if declaration == nil || declaration.Initializer() == nil {
		return false
	}
	call := securitybindings.StripExpression(declaration.Initializer())
	if !ast.IsCallExpression(call) {
		return false
	}
	if !isJSONCall(call, "parse", reader.context.Checker) {
		return false
	}
	source := newDirectReader(reader.context, reader.options)
	source.visited = reader.visited
	if !source.value(astkit.Argument(call, 0), depth+1) {
		return false
	}
	// The sink does not receive the parsed text itself, so only a call that verifies it counts as a check.
	reader.container = append(reader.container, source.read...)
	return true
}

// isDecoratedRequestText: Nest's `@Query('next') next: string`, with no pipe that could validate it.
func isDecoratedRequestText(parameter *ast.Node, routeParams bool, typeChecker *checker.Checker) bool {
	if declared := parameter.Type(); declared != nil && declared.Kind != ast.KindStringKeyword {
		return false
	}
	decorators := parameter.Decorators()
	if len(decorators) != 1 {
		return false
	}
	call := securitybindings.StripExpression(decorators[0].Expression())
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 || !ast.IsStringLiteralLike(astkit.Argument(call, 0)) {
		return false
	}
	binding := securitybindings.ImportedFrom(securitybindings.StripExpression(call.Expression()), typeChecker)
	return binding != nil && binding.Module == "@nestjs/common" && binding.Exported != nil &&
		(requestValueDecorators[*binding.Exported] || (routeParams && *binding.Exported == "Param")) &&
		!hasPipe(tsx.Parent(parameter))
}

// hasPipe: `@UsePipes(...)` on the handler or its class checks every parameter.
func hasPipe(method *ast.Node) bool {
	for _, owner := range []*ast.Node{method, tsx.Parent(method)} {
		if slices.ContainsFunc(owner.Decorators(), func(decorator *ast.Node) bool {
			call := securitybindings.StripExpression(decorator.Expression())
			return ast.IsCallExpression(call) && ast.IsIdentifier(call.Expression()) && call.Expression().Text() == "UsePipes"
		}) {
			return true
		}
	}
	return false
}

func isGlobalCall(call *ast.Node, name string, typeChecker *checker.Checker) bool {
	return coresyntaxast.IsUnshadowedGlobal(securitybindings.StripExpression(call.Expression()), name, typeChecker)
}
