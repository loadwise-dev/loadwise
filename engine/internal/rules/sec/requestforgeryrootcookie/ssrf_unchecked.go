package requestforgeryrootcookie

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// A confirmed host shows by default only when everything that could check it is on screen: the request is read in the
// function that sends the request out, nothing there or in its registration tests the value, and no option can filter
// the connection. A value that arrives through parameters may have been verified by the caller, which this cannot see.

var requestObjectNames = map[string]bool{"req": true, "request": true, "ctx": true}
var requestPayloadNames = map[string]bool{"query": true, "body": true, "params": true}

// requestPayloadReads is how a file with a proven finding reads one of requestPayloadNames.
var requestPayloadReads = []string{".query", ".body", ".params"}

// connectionOptionNames can refuse private addresses when the socket opens, or send the request through an egress proxy.
var connectionOptionNames = []string{"agent", "httpAgent", "httpsAgent", "dispatcher", "lookup", "proxy", "hooks"}
var bodySecondModules = map[string]bool{"axios": true, "@nestjs/axios": true, "needle": true}
var urlAddressNames = []string{"host", "hostname", "href", "protocol", "port"}

// requestCheckName is a helper that may look at the address when it is handed the whole request.
var requestCheckName = jsre.MustCompile(`valid|check|assert|verif|allow|guard|safe|ensure|permit|restrict|sanit|filter|block`, "i")

// callerCheckName is middleware that decides who calls or how often, not which host they name.
var callerCheckName = jsre.MustCompile(`auth|log(?:ged)?_?in|jwt|session|limit|admin`, "i")
var routeCheckName = jsre.MustCompile(`^(?:schema|pre\w+|on[A-Z]\w*|validat\w+|middlewares?|guards?)$`, "")

// hostFlow is what one function does with the value that picks the host. names hold or feed the URL, payloads are the
// request reads behind them (`query.url`), and derived are locals computed from either.
type hostFlow struct {
	call, expression, function *ast.Node
	names, derived, payloads   map[string]bool
	context                    *model.SecurityRuleContext
}

func isUncheckedRequestHost(call, expression *ast.Node, client *clientCallRecord, trace *model.Trace, context *model.SecurityRuleContext) bool {
	function := ast.FindAncestor(call.Parent, ast.IsFunctionLike)
	source := trace.SourceNode
	if function == nil || source == nil || ast.FindAncestor(source.Parent, ast.IsFunctionLike) != function &&
		source.Parent != function {
		return false
	}
	flow := &hostFlow{
		call: call, expression: expression, function: function, context: context,
		names: map[string]bool{}, derived: map[string]bool{}, payloads: map[string]bool{},
	}
	flow.follow(expression)
	if len(flow.payloads) == 0 {
		return false
	}
	flow.collectDerived()
	return !flow.isChecked() && !flow.isCheckedOutside() && !mayFilterConnection(call, expression, client, context)
}

// mayFilterConnection: an options spread, a custom agent, or options this cannot read may refuse private addresses.
func mayFilterConnection(call, expression *ast.Node, client *clientCallRecord, context *model.SecurityRuleContext) bool {
	arguments := astkit.Arguments(call)
	sendsBody := bodySecondModules[client.module] && slices.Contains([]string{"post", "put", "patch"}, client.method)
	for index, argument := range arguments {
		if argument == expression || ast.IsFunctionLike(strip(argument)) || ast.IsStringLiteralLike(strip(argument)) ||
			sendsBody && index == 1 {
			continue
		}
		if filtersConnection(argument, context) {
			return true
		}
	}
	return client.defaults != nil && filtersConnection(client.defaults, context)
}

func filtersConnection(argument *ast.Node, context *model.SecurityRuleContext) bool {
	options := optionsObject(argument, context)
	if options == nil {
		return true
	}
	return slices.ContainsFunc(options.Properties(), func(property *ast.Node) bool {
		name := property.Name()
		return ast.IsSpreadAssignment(property) ||
			name != nil && ast.IsIdentifier(name) && slices.Contains(connectionOptionNames, name.Text())
	})
}

// payloadKey is `query.url` for `req.query.url`, whatever the request object is called, and "" for anything else.
func payloadKey(node *ast.Node) (key string, root *ast.Node) {
	if !ast.IsPropertyAccessExpression(node) {
		return "", nil
	}
	var members []string
	root = node
	for ast.IsPropertyAccessExpression(root) {
		members = append(members, root.Name().Text())
		root = strip(root.Expression())
	}
	slices.Reverse(members)
	start := slices.IndexFunc(members, func(member string) bool { return requestPayloadNames[member] })
	if start < 0 || !ast.IsIdentifier(root) || !requestObjectNames[root.Text()] {
		return "", nil
	}
	return strings.Join(members[start:], "."), root
}

// requestPayload is the payloadKey of a read through a parameter of the function, "" for anything else.
func (flow *hostFlow) requestPayload(node *ast.Node) string {
	key, root := payloadKey(node)
	if key == "" {
		return ""
	}
	for _, parameter := range flow.function.Parameters() {
		if name := parameter.Name(); name != nil && ast.IsIdentifier(name) && name.Text() == root.Text() {
			return key
		}
	}
	return ""
}

func walk(node *ast.Node, visit func(*ast.Node)) {
	visit(node)
	node.ForEachChild(func(child *ast.Node) bool {
		walk(child, visit)
		return false
	})
}

// walkHost visits what can name the host: a template stops where its literal text starts the path or query. visit
// reports whether to look inside the node.
func walkHost(node *ast.Node, visit func(*ast.Node) bool) {
	if !ast.IsTemplateExpression(node) {
		if visit(node) {
			node.ForEachChild(func(child *ast.Node) bool {
				walkHost(child, visit)
				return false
			})
		}
		return
	}
	for _, span := range node.AsTemplateExpression().TemplateSpans.Nodes {
		walkHost(span.Expression(), visit)
		if text := span.AsTemplateSpan().Literal.Text(); strings.HasPrefix(text, "/") || strings.HasPrefix(text, "?") {
			return
		}
	}
}

// follow traces the URL back through the locals of the function to the request reads that feed them.
func (flow *hostFlow) follow(value *ast.Node) {
	walkHost(value, func(node *ast.Node) bool {
		if payload := flow.requestPayload(node); payload != "" {
			flow.payloads[payload] = true
			return false
		}
		if !ast.IsIdentifier(node) || isPropertyName(node) || flow.names[node.Text()] || requestObjectNames[node.Text()] {
			return true
		}
		name := node.Text()
		flow.names[name] = true
		walk(flow.function, func(writer *ast.Node) {
			if ast.IsVariableDeclaration(writer) && writer.Initializer() != nil && declaresName(writer.Name(), name) {
				flow.follow(writer.Initializer())
			} else if left, right := assignment(writer); left != nil && ast.IsIdentifier(left) && left.Text() == name {
				flow.follow(right)
			}
		})
		return true
	})
}

func assignment(node *ast.Node) (left, right *ast.Node) {
	if !ast.IsBinaryExpression(node) || !isAssignmentToken(node.AsBinaryExpression().OperatorToken.Kind) {
		return nil, nil
	}
	return strip(node.AsBinaryExpression().Left), node.AsBinaryExpression().Right
}

func boundNames(binding *ast.Node) []string {
	var names []string
	walk(binding, func(node *ast.Node) {
		if ast.IsIdentifier(node) && node.Parent != nil && node.Parent.Name() == node {
			names = append(names, node.Text())
		}
	})
	return names
}

func declaresName(binding *ast.Node, name string) bool {
	return slices.Contains(boundNames(binding), name)
}

// collectDerived finds the locals that hold something learned about the value (`const host = new URL(url).host`,
// `const trusted = url.startsWith(origin)`): testing one of them tests the value.
func (flow *hostFlow) collectDerived() {
	derive := func(names ...string) {
		for _, name := range names {
			if !flow.names[name] {
				flow.derived[name] = true
			}
		}
	}
	walk(flow.function, func(node *ast.Node) {
		switch {
		case ast.IsVariableDeclaration(node) && node.Initializer() != nil:
			// The other fields of `const { url, code } = req.query` say nothing about the host, and neither does the
			// answer of the request itself.
			if key, _ := payloadKey(strip(node.Initializer())); key == "" && !flow.sendsRequest(node.Initializer()) &&
				flow.mentions(node.Initializer()) {
				derive(boundNames(node.Name())...)
			}
		case ast.IsFunctionDeclaration(node) && node != flow.function && node.Name() != nil:
			if flow.mentions(node.Body()) && !flow.sendsRequest(node) {
				derive(node.Name().Text())
			}
		default:
			left, right := assignment(node)
			if left != nil && ast.IsIdentifier(left) && !flow.sendsRequest(right) &&
				(flow.mentions(right) || flow.guardOf(node) != nil) {
				derive(left.Text())
			}
		}
	})
}

// mentions: node reads the value, a part of it, or the payload object that carries it.
func (flow *hostFlow) mentions(node *ast.Node) bool {
	if node == nil {
		return false
	}
	if key, _ := payloadKey(node); key != "" {
		for payload := range flow.payloads {
			if key == payload || strings.HasPrefix(key, payload+".") || strings.HasPrefix(payload, key+".") {
				return true
			}
		}
		return false
	}
	if ast.IsIdentifier(node) && !isPropertyName(node) && (flow.names[node.Text()] || flow.derived[node.Text()]) {
		return true
	}
	return node.ForEachChild(flow.mentions)
}

func contains(node, inner *ast.Node) bool {
	return node.Pos() <= inner.Pos() && node.End() >= inner.End()
}

// isChecked: ahead of the request, something is handed the value, or a condition on it decides whether the request
// runs or which host it goes to. Testing only that the value is present does not count.
func (flow *hostFlow) isChecked() bool {
	checked := false
	walk(flow.function, func(node *ast.Node) {
		insideCall := contains(flow.call, node)
		if checked || node.Pos() > flow.call.Pos() && !insideCall || insideCall && !contains(flow.expression, node) {
			return
		}
		switch {
		case ast.IsCallExpression(node) || ast.IsNewExpression(node):
			checked = flow.isCheckingCall(node)
		case ast.IsIfStatement(node):
			statement := node.AsIfStatement()
			checked = flow.tests(statement.Expression) && (contains(node, flow.call) || leaves(node))
		case ast.IsSwitchStatement(node):
			checked = flow.mentions(node.Expression()) && (contains(node, flow.call) || leaves(node))
		case ast.IsConditionalExpression(node):
			conditional := node.AsConditionalExpression()
			checked = flow.tests(conditional.Condition) && (contains(node, flow.call) ||
				flow.mentions(conditional.WhenTrue) && !isAliasTest(conditional.Condition, true) ||
				flow.mentions(conditional.WhenFalse) && !isAliasTest(conditional.Condition, false))
		case ast.IsBinaryExpression(node):
			checked = flow.isCheckingBinary(node)
		}
	})
	return checked
}

func (flow *hostFlow) isCheckingCall(call *ast.Node) bool {
	if call == flow.call || flow.sendsRequest(call) || flow.onlyBuildsAddress(call) {
		return false
	}
	// `name.replace(/[^a-z]/g, '')` leaves no character that can end the host.
	if callee := strip(call.Expression()); ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "replace" &&
		flow.mentions(callee.Expression()) && strings.Contains(nodeText(call), "[^") {
		return true
	}
	checksRequest := requestCheckName.Test(astkit.StaticName(call.Expression()))
	return slices.ContainsFunc(astkit.Arguments(call), func(argument *ast.Node) bool {
		argument = strip(argument)
		return flow.mentions(argument) ||
			checksRequest && ast.IsIdentifier(argument) && requestObjectNames[argument.Text()]
	})
}

// onlyBuildsAddress: parsing, converting or logging the value refuses no host, and neither does a local helper that
// only puts it into text.
func (flow *hostFlow) onlyBuildsAddress(call *ast.Node) bool {
	callee := strip(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		owner := strip(callee.Expression())
		return ast.IsIdentifier(owner) && owner.Text() == "console"
	}
	if !ast.IsIdentifier(callee) {
		return false
	}
	if slices.Contains([]string{"URL", "String", "decodeURIComponent"}, callee.Text()) {
		return true
	}
	returned := returnedExpression(astkit.ValueDeclaration(callee, flow.context.Checker))
	if returned == nil {
		return false
	}
	plain := true
	walk(returned, func(node *ast.Node) {
		switch node.Kind {
		case ast.KindCallExpression, ast.KindNewExpression, ast.KindConditionalExpression, ast.KindElementAccessExpression:
			plain = false
		}
	})
	return plain
}

func returnedExpression(declaration *ast.Node) *ast.Node {
	if declaration != nil && ast.IsVariableDeclaration(declaration) {
		declaration = strip(declaration.Initializer())
	}
	if declaration == nil || !ast.IsFunctionLike(declaration) || declaration.Body() == nil {
		return nil
	}
	if !ast.IsBlock(declaration.Body()) {
		return declaration.Body()
	}
	return singleReturnExpression(declaration.Body())
}

// isCheckingBinary covers `url === own && fetch(url)`, a guarded assignment, and a write of a part of the parsed URL.
func (flow *hostFlow) isCheckingBinary(node *ast.Node) bool {
	binary := node.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken:
		return contains(node, flow.call) && flow.tests(binary.Left)
	}
	left, right := assignment(node)
	if left == nil {
		return false
	}
	if ast.IsPropertyAccessExpression(left) {
		owner := strip(left.Expression())
		return ast.IsIdentifier(owner) && flow.names[owner.Text()] && slices.Contains(urlAddressNames, left.Name().Text())
	}
	if !ast.IsIdentifier(left) || !flow.names[left.Text()] {
		return false
	}
	guard := flow.guardOf(node)
	if guard == nil {
		return false
	}
	condition := guard.AsIfStatement().Expression
	inThen := contains(guard.AsIfStatement().ThenStatement, node)
	// `if (!url.startsWith('http')) url = 'https://' + url` keeps whatever host the caller named.
	rewritesItself := false
	walk(right, func(part *ast.Node) {
		rewritesItself = rewritesItself || ast.IsIdentifier(part) && part.Text() == left.Text()
	})
	if rewritesItself {
		return false
	}
	// A constant written in one branch leaves the caller's value to the other.
	return !isAliasTest(condition, inThen == flow.mentions(right))
}

// guardOf is the nearest if statement around node whose condition tests the value, or nil.
func (flow *hostFlow) guardOf(node *ast.Node) *ast.Node {
	for current := node.Parent; current != nil && current != flow.function; current = current.Parent {
		if ast.IsIfStatement(current) && !contains(current.AsIfStatement().Expression, node) &&
			flow.tests(current.AsIfStatement().Expression) {
			return current
		}
	}
	return nil
}

func (flow *hostFlow) tests(condition *ast.Node) bool {
	return flow.mentions(condition) && !flow.isPresenceTest(condition)
}

// sendsRequest: node is or holds a request by the same client. It hands the value to the network, not to a check.
func (flow *hostFlow) sendsRequest(node *ast.Node) bool {
	callee := nodeText(flow.call.Expression())
	found := false
	walk(node, func(child *ast.Node) {
		found = found || ast.IsCallExpression(child) && nodeText(child.Expression()) == callee
	})
	return found || ast.FindAncestor(node.Parent, func(ancestor *ast.Node) bool {
		return ancestor != flow.call && ast.IsCallExpression(ancestor) && nodeText(ancestor.Expression()) == callee
	}) != nil
}

// isCheckedOutside: middleware or a schema registered with the handler, or a function of this file that calls it after
// reading the same field, may have refused the value already.
func (flow *hostFlow) isCheckedOutside() bool {
	if hasGuardBeside(flow.function) {
		return true
	}
	name := flow.function.Name()
	if name == nil && ast.IsVariableDeclaration(flow.function.Parent) {
		name = flow.function.Parent.Name()
	}
	if name == nil || !ast.IsIdentifier(name) {
		return false
	}
	guarded := false
	walk(ast.GetSourceFileOfNode(flow.function).AsNode(), func(node *ast.Node) {
		if guarded || !ast.IsIdentifier(node) || node == name || node.Text() != name.Text() {
			return
		}
		if ast.IsCallExpression(node.Parent) && node.Parent.Expression() == node {
			caller := ast.FindAncestor(node.Parent, ast.IsFunctionLike)
			guarded = caller != nil && caller != flow.function && flow.mentionsPayload(caller)
			return
		}
		guarded = hasGuardBeside(node)
	})
	return guarded
}

func (flow *hostFlow) mentionsPayload(node *ast.Node) bool {
	return (&hostFlow{payloads: flow.payloads}).mentions(node)
}

// hasGuardBeside climbs the calls a handler is passed through and looks at what is registered next to it.
func hasGuardBeside(handler *ast.Node) bool {
	node := handler
	for {
		parent := node.Parent
		switch {
		case ast.IsParenthesizedExpression(parent):
		case ast.IsCallExpression(parent) && slices.Contains(astkit.Arguments(parent), node):
			if slices.ContainsFunc(astkit.Arguments(parent), func(sibling *ast.Node) bool {
				return sibling != node && mayCheckRequest(strip(sibling))
			}) {
				return true
			}
		case ast.IsPropertyAssignment(parent):
		case ast.IsObjectLiteralExpression(parent):
			if slices.ContainsFunc(parent.Properties(), func(property *ast.Node) bool {
				return property.Name() != nil && routeCheckName.Test(astkit.StaticName(property.Name()))
			}) {
				return true
			}
		default:
			return false
		}
		node = parent
	}
}

func mayCheckRequest(sibling *ast.Node) bool {
	if ast.IsStringLiteralLike(sibling) {
		return false
	}
	if ast.IsCallExpression(sibling) {
		sibling = strip(sibling.Expression())
	}
	return !callerCheckName.Test(astkit.StaticName(sibling))
}

func isPropertyName(identifier *ast.Node) bool {
	parent := identifier.Parent
	return parent != nil && (ast.IsPropertyAccessExpression(parent) || ast.IsPropertyAssignment(parent)) &&
		parent.Name() == identifier
}

// isPresenceTest: the condition asks only whether the value is there and of what type.
func (flow *hostFlow) isPresenceTest(condition *ast.Node) bool {
	condition = strip(condition)
	switch {
	case ast.IsIdentifier(condition):
		// A derived local can be the verdict of a check.
		return !flow.derived[condition.Text()]
	case ast.IsPropertyAccessExpression(condition):
		return flow.isPresenceTest(condition.Expression())
	case ast.IsPrefixUnaryExpression(condition):
		return flow.isPresenceTest(condition.AsPrefixUnaryExpression().Operand)
	case ast.IsBinaryExpression(condition):
		binary := condition.AsBinaryExpression()
		switch binary.OperatorToken.Kind {
		case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken:
			return flow.isPresenceTest(binary.Left) && flow.isPresenceTest(binary.Right)
		}
		// A type check says nothing about which host the text names.
		if ast.IsTypeOfExpression(strip(binary.Left)) {
			return true
		}
		right := strip(binary.Right)
		if isNullKeyword(right) || ast.IsIdentifier(right) && right.Text() == "undefined" ||
			ast.IsStringLiteralLike(right) && right.Text() == "" {
			return flow.isPresenceTest(binary.Left)
		}
	}
	return !flow.mentions(condition)
}

// isAliasTest: the branch runs for every text except the literals compared, as in `region === 'us' ? 'com' : region`.
// That replaces a few spellings and lets any other host through.
func isAliasTest(condition *ast.Node, whenTrue bool) bool {
	condition = strip(condition)
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindEqualsEqualsEqualsToken, ast.KindEqualsEqualsToken:
		return !whenTrue && ast.IsStringLiteralLike(strip(binary.Right))
	case ast.KindExclamationEqualsEqualsToken, ast.KindExclamationEqualsToken:
		return whenTrue && ast.IsStringLiteralLike(strip(binary.Right))
	case ast.KindBarBarToken:
		return !whenTrue && isAliasTest(binary.Left, false) && isAliasTest(binary.Right, false)
	case ast.KindAmpersandAmpersandToken:
		return whenTrue && isAliasTest(binary.Left, true) && isAliasTest(binary.Right, true)
	}
	return false
}

// leaves: the statement can end the function or loop step, which makes it a guard.
func leaves(statement *ast.Node) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found || ast.IsFunctionLike(node) {
			return
		}
		switch node.Kind {
		case ast.KindReturnStatement, ast.KindThrowStatement, ast.KindContinueStatement, ast.KindBreakStatement:
			found = true
			return
		}
		node.ForEachChild(func(child *ast.Node) bool {
			visit(child)
			return false
		})
	}
	visit(statement)
	return found
}
