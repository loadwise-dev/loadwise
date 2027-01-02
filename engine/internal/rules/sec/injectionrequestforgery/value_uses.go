// What a function does with a request value before the value reaches a sink: a comparison, a lookup or a call that
// receives it may limit it, and then a finding is not proven.
package injectionrequestforgery

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// valueUses holds the expressions that name one request value, and which uses of it count as a check.
type valueUses struct {
	context *model.SecurityRuleContext
	read    []*ast.Node
	// container is the text the value was parsed from. Passing it on is no check unless the callee's name says so.
	container []*ast.Node
	// paths name the value where no expression does, as when a caller read it.
	paths []requestPath
	// anyCall counts every call that receives the value; otherwise one inside a condition or named as a check.
	anyCall bool
	// substringTests: see DirectRead.
	substringTests bool
	// lengthTests counts a read of the value's `length`.
	lengthTests bool
	// methodCalls counts every method of the value: an object sent in place of a string has none, so the call throws.
	methodCalls bool
	isHelper    bool
	// carriers names the functions around the sink: a call of one brings the value there, whatever its name says.
	carriers map[string]bool
}

var substringTestMethods = jskit.SetOf("includes", "indexOf")
var encodingFunctions = []string{"String", "encodeURIComponent", "encodeURI", "decodeURIComponent", "decodeURI"}
var rewritingMethods = jskit.SetOf("replace", "replaceAll", "split", "concat")
var listMethods = jskit.SetOf("some", "every", "find", "findIndex", "findLast", "filter", "forEach", "map", "reduce")

// A callee that only records or sends the value.
var outputNames = jskit.SetOf("console", "logger", "log", "res", "response", "reply")

var checkingName = jsre.MustCompile(`valid|sanit|schema|check|assert|verif|parse|plainTo|hmac|signature|^cast`, "i")
var requestCheckingName = jsre.MustCompile(`valid|sanit|schema|check|assert`, "i")

// A rejected `//` or `:` leaves only paths, unlike a test for a wanted host.
var urlPunctuation = jsre.MustCompile(`^[/:\\.]+$`, "")

// ValueChecks says what counts as a check for a value that reaches the sink through other functions.
type ValueChecks struct {
	LengthTests bool
	MethodCalls bool
}

// IsTracedValueChecked reports whether the function around the sink, the function that reads the request or a check in
// front of that function may limit the traced value.
func IsTracedValueChecked(value, sink *ast.Node, trace *model.Trace, context *model.SecurityRuleContext, checks ValueChecks) bool {
	uses := &valueUses{context: context, lengthTests: checks.LengthTests, methodCalls: checks.MethodCalls}
	if node := securitybindings.StripExpression(value); node != nil && isReference(node) {
		uses.read = append(uses.read, node)
	}
	if uses.isExamined(sink) {
		return true
	}
	source, ok := requestPathOf(trace.SourceNode, context.Checker, 0)
	if !ok {
		return true
	}
	// The label is the source and the field: `req.body.name` for `const { name } = req.body`.
	labelled := strings.Split(trace.Label, ".")
	if len(labelled) > 1 && (labelled[0] == "req" || labelled[0] == "request") {
		labelled = labelled[1:]
	}
	if len(labelled) > len(source.inRequest()) {
		source.names = labelled
	}
	uses = &valueUses{context: context, lengthTests: checks.LengthTests, methodCalls: checks.MethodCalls, paths: []requestPath{source}, carriers: functionNamesAround(sink)}
	position := sink
	if !encloses(source.root.Parent, sink) {
		position = nil
	}
	return uses.isExaminedIn(source.root.Parent, position) || uses.isCheckedEarlier()
}

func functionNamesAround(node *ast.Node) map[string]bool {
	names := map[string]bool{}
	for function := functionAround(node); function != nil && !ast.IsSourceFile(function); function = functionAround(function) {
		names[handlerName(function)] = true
	}
	return names
}

func encloses(outer, inner *ast.Node) bool {
	return tsx.FindAncestor(inner, func(node *ast.Node) bool { return node == outer }) != nil
}

func isReference(node *ast.Node) bool {
	return ast.IsIdentifier(node) || ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)
}

func functionAround(node *ast.Node) *ast.Node {
	return tsx.FindAncestor(tsx.Parent(node), func(ancestor *ast.Node) bool {
		return ast.IsFunctionLike(ancestor) || ast.IsSourceFile(ancestor)
	})
}

// isExamined looks at the function around the sink and at every function out to the one that declares the value, since
// a callback runs after the checks of its handler.
func (uses *valueUses) isExamined(sink *ast.Node) bool {
	scope := functionAround(sink)
	for _, read := range append(slices.Clone(uses.read), uses.container...) {
		owner := uses.declaringFunction(read)
		if owner != nil && encloses(owner, scope) {
			scope = owner
		}
	}
	return uses.isExaminedIn(scope, sink)
}

func (uses *valueUses) declaringFunction(read *ast.Node) *ast.Node {
	if path, ok := requestPathOf(read, uses.context.Checker, 0); ok {
		return functionAround(path.root)
	}
	if !ast.IsIdentifier(read) {
		return nil
	}
	if declaration := astkit.ValueDeclaration(read, uses.context.Checker); declaration != nil {
		return functionAround(declaration)
	}
	return nil
}

// isExaminedIn searches the scope up to the sink, or all of it when sink is nil.
func (uses *valueUses) isExaminedIn(scope, sink *ast.Node) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if sink != nil && node.Pos() >= sink.End() && !ast.IsFunctionDeclaration(node) {
			return false
		}
		if node != scope && ast.IsFunctionLike(node) && !uses.runsBeforeSink(node, sink) {
			return false
		}
		if isReference(node) && uses.isCheckedAt(node, sink) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}

// runsBeforeSink: a nested function that holds the sink, runs for list entries, or has a name to be called by. Any other
// callback runs later or answers a different question.
func (uses *valueUses) runsBeforeSink(function, sink *ast.Node) bool {
	parent := tsx.Parent(function)
	if uses.isHelper || ast.IsFunctionDeclaration(function) || ast.IsVariableDeclaration(parent) || (sink != nil && encloses(function, sink)) {
		return true
	}
	if !ast.IsCallExpression(parent) {
		return false
	}
	callee := securitybindings.StripExpression(parent.Expression())
	return ast.IsPropertyAccessExpression(callee) && listMethods[callee.Name().Text()]
}

func (uses *valueUses) isCheckedAt(node, sink *ast.Node) bool {
	typeChecker := uses.context.Checker
	isSame := func(read *ast.Node) bool { return isSameReference(node, read, typeChecker) }
	if slices.ContainsFunc(uses.read, isSame) {
		return uses.isTestedBy(node, sink)
	}
	if slices.ContainsFunc(uses.container, isSame) {
		call, isDirect := receivingCall(node, sink)
		return call != nil && !isJSONCall(call, "parse", typeChecker) &&
			// `createHmac('sha256', key).update(state)`
			(checkingName.Test(calleeName(call)) || (isDirect && calleeName(call) == "update"))
	}
	path, ok := requestPathOf(node, typeChecker, 0)
	if !ok {
		return false
	}
	paths := uses.paths
	for _, read := range uses.read {
		if readPath, isPath := requestPathOf(read, typeChecker, 0); isPath {
			paths = append(slices.Clip(paths), readPath)
		}
	}
	for _, read := range paths {
		names, readNames := path.inRequest(), read.inRequest()
		if path.root != read.root || len(names) > len(readNames) || !slices.Equal(names, readNames[:len(names)]) {
			continue
		}
		switch {
		case len(names) == len(readNames) && len(names) > 1:
			return uses.isTestedBy(node, sink) || (!ast.IsIdentifier(node) && ast.IsAssignmentTarget(node))
		case len(names) == 1:
			return ast.IsAssignmentTarget(node) || uses.isGroupTested(node, sink, checkingName)
		case len(names) == 0:
			return uses.isGroupTested(node, sink, requestCheckingName)
		}
	}
	return false
}

// isGroupTested: `schema.validate(req.body)` and `validRequest(req)` check every field at once.
func (uses *valueUses) isGroupTested(node, sink *ast.Node, name *jsre.Regexp) bool {
	call, _ := receivingCall(node, sink)
	return call != nil && !isJSONCall(call, "", uses.context.Checker) && name.Test(calleeName(call))
}

func isSameReference(node, read *ast.Node, typeChecker *checker.Checker) bool {
	if secmisc.SameValue(node, read, typeChecker) {
		return true
	}
	parent := tsx.Parent(node)
	return ast.IsIdentifier(node) && ast.IsIdentifier(read) && ast.IsShorthandPropertyAssignment(parent) &&
		typeChecker.GetShorthandAssignmentValueSymbol(parent) == typeChecker.GetSymbolAtLocation(read)
}

// outermostValue climbs over what hands the value on unchanged: wrappers, fallbacks, texts and literals that hold it.
// isDirect is false once the value sits inside an object or array.
func outermostValue(node *ast.Node) (value *ast.Node, isDirect bool) {
	value, isDirect = node, true
	for {
		parent := tsx.Parent(value)
		if parent == nil {
			return value, isDirect
		}
		switch parent.Kind {
		case ast.KindParenthesizedExpression, ast.KindAsExpression, ast.KindNonNullExpression, ast.KindSatisfiesExpression,
			ast.KindTypeAssertionExpression, ast.KindAwaitExpression, ast.KindTemplateSpan, ast.KindTemplateExpression:
		case ast.KindPropertyAssignment, ast.KindShorthandPropertyAssignment, ast.KindObjectLiteralExpression,
			ast.KindArrayLiteralExpression, ast.KindSpreadAssignment, ast.KindSpreadElement:
			isDirect = false
		case ast.KindConditionalExpression:
			if parent.AsConditionalExpression().Condition == value {
				return value, isDirect
			}
		case ast.KindBinaryExpression:
			switch parent.AsBinaryExpression().OperatorToken.Kind {
			case ast.KindBarBarToken, ast.KindQuestionQuestionToken, ast.KindPlusToken:
			default:
				return value, isDirect
			}
		default:
			return value, isDirect
		}
		value = parent
	}
}

// receivingCall is the call, other than the sink, that takes the value as an argument.
func receivingCall(node, sink *ast.Node) (call *ast.Node, isDirect bool) {
	value, isDirect := outermostValue(node)
	parent := tsx.Parent(value)
	if parent == nil || parent == sink || (!ast.IsCallExpression(parent) && !ast.IsNewExpression(parent)) ||
		!slices.Contains(tsx.Arguments(parent), value) {
		return nil, false
	}
	return parent, isDirect
}

func calleeName(call *ast.Node) string {
	callee := securitybindings.StripExpression(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text()
	}
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	return ""
}

func isJSONCall(call *ast.Node, method string, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := securitybindings.StripExpression(call.Expression())
	return ast.IsPropertyAccessExpression(callee) && (method == "" || callee.Name().Text() == method) &&
		coresyntaxast.IsUnshadowedGlobal(securitybindings.StripExpression(callee.Expression()), "JSON", typeChecker)
}

var comparisonOperators = map[ast.Kind]bool{
	ast.KindEqualsEqualsToken: true, ast.KindEqualsEqualsEqualsToken: true,
	ast.KindExclamationEqualsToken: true, ast.KindExclamationEqualsEqualsToken: true,
	ast.KindLessThanToken: true, ast.KindGreaterThanToken: true,
	ast.KindLessThanEqualsToken: true, ast.KindGreaterThanEqualsToken: true,
	ast.KindInKeyword: true, ast.KindInstanceOfKeyword: true,
}

// Comparing with these only asks whether the value was sent.
var absentTexts = jskit.SetOf("", "undefined", "null")

func (uses *valueUses) isAbsence(node *ast.Node) bool {
	value := securitybindings.StripExpression(node)
	return value.Kind == ast.KindNullKeyword ||
		(ast.IsStringLiteralLike(value) && absentTexts[value.Text()]) ||
		coresyntaxast.IsUnshadowedGlobal(value, "undefined", uses.context.Checker)
}

func (uses *valueUses) isTestedBy(node, sink *ast.Node) bool {
	if call, isDirect := receivingCall(node, sink); call != nil {
		return uses.isTestedByCall(call, node, isDirect, sink)
	}
	value, _ := outermostValue(node)
	parent := tsx.Parent(value)
	switch {
	case parent == nil || parent == sink:
		return false
	case ast.IsPropertyAccessExpression(parent) && parent.Expression() == value:
		return uses.isTestedByMember(parent, sink)
	case ast.IsElementAccessExpression(parent):
		// `value[0] === '/'` tests the value.
		return parent.AsElementAccessExpression().ArgumentExpression == value || uses.isTestedBy(parent, sink)
	case ast.IsBinaryExpression(parent):
		binary := parent.AsBinaryExpression()
		if !comparisonOperators[binary.OperatorToken.Kind] {
			return false
		}
		other := binary.Left
		if other == value {
			other = binary.Right
		}
		return !uses.isAbsence(other)
	}
	return ast.IsSwitchStatement(parent)
}

func (uses *valueUses) isTestedByMember(access, sink *ast.Node) bool {
	method := access.Name().Text()
	call := tsx.Parent(access)
	if call == sink {
		return false
	}
	if call == nil || !ast.IsCallExpression(call) || call.Expression() != access {
		return uses.lengthTests && method == "length"
	}
	switch {
	case uses.methodCalls && method != "toString":
		return true
	case keepingMethods[method]:
		// `value.trim().startsWith('/')` tests the value.
		return uses.isTestedBy(call, sink)
	case uses.substringTests && substringTestMethods[method]:
		return limitsText(call, method)
	}
	// A rewritten copy is no test, and the trace already judged whether the copy is what reaches the sink.
	return uses.anyCall || !rewritingMethods[method]
}

// limitsText: a substring test that fixes how the text starts, or that looks for what makes a URL absolute.
func limitsText(call *ast.Node, method string) bool {
	if text := securitybindings.StripExpression(astkit.Argument(call, 0)); text != nil && ast.IsStringLiteralLike(text) && urlPunctuation.Test(text.Text()) {
		return true
	}
	parent := tsx.Parent(call)
	if method != "indexOf" || !ast.IsBinaryExpression(parent) {
		return false
	}
	isZero := func(side *ast.Node) bool { return ast.IsNumericLiteral(side) && side.Text() == "0" }
	binary := parent.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindGreaterThanEqualsToken, ast.KindLessThanToken:
		return false
	}
	return isZero(binary.Left) || isZero(binary.Right)
}

func (uses *valueUses) isTestedByCall(call, node *ast.Node, isDirect bool, sink *ast.Node) bool {
	typeChecker := uses.context.Checker
	if ast.IsCallExpression(call) {
		// `new URL(String(value))` still parses the value.
		if slices.ContainsFunc(encodingFunctions, func(name string) bool { return isGlobalCall(call, name, typeChecker) }) {
			return uses.isTestedBy(call, sink)
		}
		if isJSONCall(call, "", typeChecker) || isOutputCall(call) || calleeName(call) == "isArray" {
			return false
		}
	}
	if isDirect && (uses.carriers[calleeName(call)] || (!uses.isHelper && uses.helperIgnores(call, node))) {
		return false
	}
	return (uses.anyCall && !isInsideSentence(node)) || checkingName.Test(calleeName(call)) || (isDirect && isInCondition(call))
}

// A statement or an expression, unlike a lookup key such as `sort:name`.
var sentenceText = jsre.MustCompile(`[\s(]`, "")

// isInsideSentence: another query built from the same value, `query('SELECT ' + value)`, is no check of it.
func isInsideSentence(node *ast.Node) bool {
	for parent := tsx.Parent(node); parent != nil; parent = tsx.Parent(parent) {
		switch {
		case ast.IsTemplateExpression(parent):
			template := parent.AsTemplateExpression()
			if sentenceText.Test(template.Head.Text()) || slices.ContainsFunc(template.TemplateSpans.Nodes, func(span *ast.Node) bool {
				return sentenceText.Test(span.AsTemplateSpan().Literal.Text())
			}) {
				return true
			}
		case ast.IsBinaryExpression(parent):
			binary := parent.AsBinaryExpression()
			for _, side := range []*ast.Node{binary.Left, binary.Right} {
				if ast.IsStringLiteralLike(side) && sentenceText.Test(side.Text()) {
					return true
				}
			}
		case ast.IsCallExpression(parent) || ast.IsNewExpression(parent):
			return false
		}
	}
	return false
}

// isOutputCall: `console.log(value)`, `this.logger.info(value)` or `res.status(400).send(value)`.
func isOutputCall(call *ast.Node) bool {
	node := securitybindings.StripExpression(call.Expression())
	for {
		switch {
		case ast.IsCallExpression(node):
			node = securitybindings.StripExpression(node.Expression())
		case ast.IsPropertyAccessExpression(node):
			if outputNames[node.Name().Text()] {
				return true
			}
			node = securitybindings.StripExpression(node.Expression())
		default:
			return ast.IsIdentifier(node) && outputNames[node.Text()]
		}
	}
}

// helperIgnores: the called project function never tests the parameter that receives the value.
func (uses *valueUses) helperIgnores(call, node *ast.Node) bool {
	value, _ := outermostValue(node)
	signature := uses.context.Checker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return false
	}
	declaration := signature.Declaration()
	if !ast.IsFunctionLike(declaration) || declaration.Body() == nil {
		return false
	}
	parameters := tsx.Parameters(declaration)
	position := slices.Index(tsx.Arguments(call), value)
	if position >= len(parameters) || !ast.IsIdentifier(parameters[position].Name()) ||
		parameters[position].AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	inside := *uses
	inside.read, inside.container, inside.paths = []*ast.Node{parameters[position].Name()}, nil, nil
	inside.isHelper = true
	return !inside.isExaminedIn(declaration, nil)
}

// isInCondition: the call's answer decides which code runs.
func isInCondition(call *ast.Node) bool {
	node := call
	for parent := tsx.Parent(node); parent != nil; node, parent = parent, tsx.Parent(parent) {
		switch parent.Kind {
		case ast.KindParenthesizedExpression, ast.KindAwaitExpression, ast.KindAsExpression, ast.KindNonNullExpression:
		case ast.KindPrefixUnaryExpression:
			return parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
		case ast.KindIfStatement:
			return parent.Expression() == node
		case ast.KindConditionalExpression:
			return parent.AsConditionalExpression().Condition == node
		case ast.KindBinaryExpression:
			operator := parent.AsBinaryExpression().OperatorToken.Kind
			return operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken || comparisonOperators[operator]
		default:
			return false
		}
	}
	return false
}
