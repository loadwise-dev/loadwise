// Port of lib/security/request-forgery/shared.ts.
package queryloopsguard

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/seccore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// strip is `stripExpression as strip`, with the casts a JavaScript file's JSDoc adds looked through.
func strip(node *ast.Node) *ast.Node {
	return securitybindings.StripExpression(tsx.Unreparse(node))
}

// argumentAt is call.arguments[index]: nil when there is no such argument.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
}

// PathCall is pathCall.
func PathCall(node *ast.Node, method string, context *model.SecurityRuleContext) bool {
	if node == nil || !ast.IsCallExpression(node) {
		return false
	}
	library := context.LibraryCall(node)
	if library == nil || library.Module == nil || *library.Module != "path" {
		return false
	}
	name := library.Method
	if name == nil {
		name = library.Exported
	}
	return name != nil && *name == method
}

// IsPathSeparator is isPathSeparator.
func IsPathSeparator(node *ast.Node, typeChecker *checker.Checker) bool {
	value := strip(node)
	if ast.IsIdentifier(value) {
		binding := securitybindings.ImportedFrom(value, typeChecker)
		return binding != nil && binding.Module == "path" && binding.Exported != nil && *binding.Exported == "sep"
	}
	if !ast.IsPropertyAccessExpression(value) || value.Name().Text() != "sep" {
		return false
	}
	owner := strip(value.Expression())
	if !ast.IsIdentifier(owner) {
		return false
	}
	binding := securitybindings.ImportedFrom(owner, typeChecker)
	return binding != nil && binding.Module == "path"
}

// Collapses each run of `separator` to one, as replaceAll(/\\+/g, '\\') and replaceAll(/\/+/g, '/') do.
func collapseSeparators(text string, separator byte) string {
	var collapsed strings.Builder
	for index := 0; index < len(text); index++ {
		if text[index] == separator && index > 0 && text[index-1] == separator {
			continue
		}
		collapsed.WriteByte(text[index])
	}
	return collapsed.String()
}

// A forward slash literal establishes a boundary on POSIX and cannot match native Windows output. A root written only
// with backslashes, checked against itself plus a backslash, is the Windows boundary; on POSIX the resolved path starts
// with '/' and never passes it, so the check fails closed. A backslash can be part of a POSIX filename, so a root that
// mixes both separators is not a boundary. Use the separate path.sep proof for native separators.
func isRootWithSeparator(prefixText string, root *ast.Node) bool {
	if root == nil || !ast.IsStringLiteralLike(root) {
		return false
	}
	text := root.Text()
	windowsRoot := strings.Contains(text, "\\")
	if windowsRoot && strings.Contains(text, "/") {
		return false
	}
	separator := byte('/')
	if windowsRoot {
		separator = '\\'
	}
	directory := strings.TrimSuffix(collapseSeparators(text, separator), string(separator))
	return directory != "" && prefixText == directory+string(separator)
}

// `left + right` or the template `${left}${right}`. ok is false when the TypeScript returns undefined.
func prefixOperands(prefix *ast.Node) (left *ast.Node, right *ast.Node, ok bool) {
	if ast.IsBinaryExpression(prefix) {
		binary := prefix.AsBinaryExpression()
		if binary.OperatorToken.Kind != ast.KindPlusToken {
			return nil, nil, false
		}
		return tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right), true
	}
	if !ast.IsTemplateExpression(prefix) {
		return nil, nil, false
	}
	template := prefix.AsTemplateExpression()
	if template.Head.Text() != "" || len(template.TemplateSpans.Nodes) != 2 {
		return nil, nil, false
	}
	first, second := template.TemplateSpans.Nodes[0].AsTemplateSpan(), template.TemplateSpans.Nodes[1].AsTemplateSpan()
	if first.Literal.Text() == "" && second.Literal.Text() == "" {
		return tsx.Unreparse(first.Expression), tsx.Unreparse(second.Expression), true
	}
	return nil, nil, false
}

// IsContainedPath is isContainedPath: a path starts inside the resolved root only after the directory boundary, or when
// its relative path is neither an upward traversal nor an absolute path (which can happen across Windows drives).
func IsContainedPath(sink *ast.Node, expression *ast.Node, context *model.SecurityRuleContext) bool {
	typeChecker, taint := context.Checker, context.Taint
	target := secmisc.StableIdentifier(expression, sink, typeChecker, false)
	var resolved *ast.Node
	if target != nil {
		if declaration := secmisc.ConstantDeclaration(target, typeChecker); declaration != nil {
			resolved = strip(declaration.Initializer())
		}
	}
	if (!PathCall(resolved, "resolve", context) && !PathCall(resolved, "join", context)) || len(tsx.Arguments(resolved)) < 2 {
		return false
	}
	root := strip(argumentAt(resolved, 0))
	if !((ast.IsStringLiteralLike(root) && root.Text() != "") || secmisc.StableIdentifier(root, sink, typeChecker, false) != nil) ||
		taint.Trace(root, model.SinkKindPath, nil) != nil || taint.Trace(root, model.SinkKindArchivePath, nil) != nil {
		return false
	}

	relativeToRoot := func(node *ast.Node) bool {
		value := strip(node)
		var alias *ast.Node
		if value != nil && ast.IsIdentifier(value) {
			alias = secmisc.StableIdentifier(value, sink, typeChecker, false)
		}
		relative := value
		if alias != nil {
			relative = nil
			if declaration := secmisc.ConstantDeclaration(alias, typeChecker); declaration != nil {
				relative = strip(declaration.Initializer())
			}
		}
		return PathCall(relative, "relative", context) &&
			secmisc.SameValue(argumentAt(relative, 0), root, typeChecker) &&
			secmisc.SameValue(argumentAt(relative, 1), target, typeChecker)
	}

	// `target === root` leaves the path at the root itself; `target !== root && !target.startsWith(root + sep)`
	// rejects everything outside the root once both sides of the `&&` count as evidence.
	equalsRoot := func(condition *ast.Node, truth bool) bool {
		if !ast.IsBinaryExpression(condition) {
			return false
		}
		binary := condition.AsBinaryExpression()
		equality := ast.KindExclamationEqualsEqualsToken
		if truth {
			equality = ast.KindEqualsEqualsEqualsToken
		}
		if binary.OperatorToken.Kind != equality {
			return false
		}
		return (secmisc.SameValue(binary.Left, target, typeChecker) && secmisc.SameValue(binary.Right, root, typeChecker)) ||
			(secmisc.SameValue(binary.Right, target, typeChecker) && secmisc.SameValue(binary.Left, root, typeChecker))
	}

	// The prefix expression, followed through a const name and through `root.endsWith(sep) ? root : <root + sep>`,
	// whose true branch already ends in the separator.
	prefixValue := func(node *ast.Node) *ast.Node {
		value := strip(node)
		if value != nil && ast.IsIdentifier(value) {
			if alias := secmisc.ConstantDeclaration(value, typeChecker); alias != nil {
				value = strip(alias.Initializer())
			}
		}
		if value == nil || !ast.IsConditionalExpression(value) {
			return value
		}
		conditional := value.AsConditionalExpression()
		endsWithSeparator := secmisc.RequestTargetHelpersMethodCall(strip(conditional.Condition), "endsWith")
		separatorChecked := endsWithSeparator != nil &&
			secmisc.SameValue(endsWithSeparator.Receiver, root, typeChecker) &&
			IsPathSeparator(argumentAt(endsWithSeparator.Call, 0), typeChecker)
		if separatorChecked && secmisc.SameValue(conditional.WhenTrue, root, typeChecker) {
			return strip(conditional.WhenFalse)
		}
		return nil
	}

	boundedPrefix := func(condition *ast.Node, truth bool) bool {
		if equalsRoot(condition, truth) {
			return true
		}
		found := secmisc.RequestTargetHelpersMethodCall(condition, "startsWith")
		if !truth || found == nil || !secmisc.SameValue(found.Receiver, target, typeChecker) {
			return false
		}
		prefix := prefixValue(argumentAt(found.Call, 0))
		if prefix != nil && ast.IsStringLiteralLike(prefix) {
			return isRootWithSeparator(prefix.Text(), root)
		}
		if prefix == nil {
			return false
		}
		left, right, ok := prefixOperands(prefix)
		if !ok {
			return false
		}
		resolvedLeft := strip(left)
		return (secmisc.SameValue(left, root, typeChecker) ||
			(PathCall(resolvedLeft, "resolve", context) &&
				len(tsx.Arguments(resolvedLeft)) == 1 &&
				secmisc.SameValue(argumentAt(resolvedLeft, 0), root, typeChecker))) &&
			IsPathSeparator(right, typeChecker)
	}
	return taintpath.IsGuardedByCondition(sink, boundedPrefix) || HasRelativeBoundary(sink, relativeToRoot, context)
}

// HasRelativeBoundary is hasRelativeBoundary.
func HasRelativeBoundary(sink *ast.Node, relativeToRoot func(value *ast.Node) bool, context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	rejectsParent := func(condition *ast.Node, truth bool) bool {
		found := secmisc.RequestTargetHelpersMethodCall(condition, "startsWith")
		if truth || found == nil {
			return false
		}
		prefix := strip(argumentAt(found.Call, 0))
		return ast.IsStringLiteralLike(prefix) && prefix.Text() == ".." && relativeToRoot(found.Receiver)
	}
	rejectsAbsolute := func(condition *ast.Node, truth bool) bool {
		return !truth && PathCall(condition, "isAbsolute", context) && relativeToRoot(argumentAt(condition, 0))
	}
	rejectsParentDirectory := func(condition *ast.Node, truth bool) bool {
		found := secmisc.RequestTargetHelpersMethodCall(condition, "startsWith")
		if truth || found == nil {
			return false
		}
		prefix := strip(argumentAt(found.Call, 0))
		if !ast.IsBinaryExpression(prefix) || prefix.AsBinaryExpression().OperatorToken.Kind != ast.KindPlusToken {
			return false
		}
		binary := prefix.AsBinaryExpression()
		left := strip(binary.Left)
		return ast.IsStringLiteralLike(left) &&
			left.Text() == ".." &&
			IsPathSeparator(binary.Right, typeChecker) &&
			relativeToRoot(found.Receiver)
	}
	rejectsParentValue := func(condition *ast.Node, truth bool) bool {
		if !ast.IsBinaryExpression(condition) {
			return false
		}
		binary := condition.AsBinaryExpression()
		equality := ast.KindEqualsEqualsEqualsToken
		if truth {
			equality = ast.KindExclamationEqualsEqualsToken
		}
		if binary.OperatorToken.Kind != equality {
			return false
		}
		left := strip(binary.Left)
		right := strip(binary.Right)
		return (ast.IsStringLiteralLike(left) && left.Text() == ".." && relativeToRoot(right)) ||
			(ast.IsStringLiteralLike(right) && right.Text() == ".." && relativeToRoot(left))
	}
	return taintpath.IsGuardedByCondition(sink, rejectsAbsolute) &&
		(taintpath.IsGuardedByCondition(sink, rejectsParent) ||
			(taintpath.IsGuardedByCondition(sink, rejectsParentValue) && taintpath.IsGuardedByCondition(sink, rejectsParentDirectory)))
}

// CheckedAgainstLiteral is checkedAgainstLiteral.
func CheckedAgainstLiteral(condition *ast.Node, truth bool, matches func(node *ast.Node) bool, typeChecker *checker.Checker) bool {
	if ast.IsCallExpression(condition) && len(tsx.Arguments(condition)) == 1 && truth {
		list := secmisc.RequestTargetHelpersMethodCall(condition, "has")
		if list == nil {
			list = secmisc.RequestTargetHelpersMethodCall(condition, "includes")
		}
		return list != nil && matches(argumentAt(condition, 0)) && seccore.IsLiteralList(list.Receiver, typeChecker)
	}
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	sides := [2]*ast.Node{strip(binary.Left), strip(binary.Right)}
	equality := ast.KindExclamationEqualsEqualsToken
	if truth {
		equality = ast.KindEqualsEqualsEqualsToken
	}
	return binary.OperatorToken.Kind == equality &&
		((matches(sides[0]) && ast.IsStringLiteralLike(sides[1])) || (matches(sides[1]) && ast.IsStringLiteralLike(sides[0])))
}

// SameReference is sameReference: the same value, as identifiers of one symbol, or property chains such as
// `req.query.next` with the same names.
func SameReference(node *ast.Node, reference *ast.Node, typeChecker *checker.Checker) bool {
	value := strip(node)
	expected := strip(reference)
	if value == nil || expected == nil {
		return false
	}
	if ast.IsPropertyAccessExpression(expected) {
		return ast.IsPropertyAccessExpression(value) &&
			value.Name().Text() == expected.Name().Text() &&
			SameReference(value.Expression(), expected.Expression(), typeChecker)
	}
	return secmisc.SameValue(value, expected, typeChecker)
}

// ReferencedValues is referencedValues: the values a sink argument is built from, identifiers and request property
// chains, without callee names.
func ReferencedValues(expression *ast.Node) []*ast.Node {
	values := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		value := strip(node)
		if ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value) {
			values = append(values, value)
		} else {
			tsx.ForEachChild(value, visit)
		}
	}
	visit(expression)
	return values
}

func validatesValue(call *ast.Node, value *ast.Node, kinds []string, modes []string, context *model.SecurityRuleContext) bool {
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	return slices.ContainsFunc(ArgumentValidations(call, context.Program.TS), func(validation ValidatedArgument) bool {
		return slices.Contains(kinds, validation.Kind) && slices.Contains(modes, validation.Mode) &&
			SameReference(validation.Argument, value, context.Checker)
	})
}

// `assertSafe(value);` as an earlier statement of a block around the sink.
func precededByAssertion(sink *ast.Node, value *ast.Node, kinds []string, context *model.SecurityRuleContext) bool {
	for child, parent := sink, tsx.Parent(sink); parent != nil && !ast.IsFunctionLike(child); child, parent = parent, tsx.Parent(parent) {
		if !ast.IsBlock(parent) {
			continue
		}
		statements := tsx.Statements(parent)
		// statements.slice(0, statements.findIndex(...)): an index of -1 drops the last statement.
		end := slices.Index(statements, child)
		if end < 0 {
			end = max(len(statements)-1, 0)
		}
		asserted := slices.ContainsFunc(statements[:end], func(statement *ast.Node) bool {
			return ast.IsExpressionStatement(statement) &&
				validatesValue(strip(statement.Expression()), value, kinds, []string{"throws"}, context)
		})
		if asserted {
			return true
		}
	}
	return false
}

// IsProjectValidated is isProjectValidated: a project helper accepted the value (see
// lib/shared/analysis/function-summaries.ts) before the sink, by condition or by throwing. Helpers that return a
// sanitized copy are handled by the taint engine, which then traces nothing.
func IsProjectValidated(sink *ast.Node, expression *ast.Node, kinds []string, context *model.SecurityRuleContext) bool {
	sinkKind := model.SinkKindRedirect
	if slices.Contains(kinds, "path") {
		sinkKind = model.SinkKindPath
	}
	inputs := []*ast.Node{}
	for _, value := range ReferencedValues(expression) {
		if context.Taint.Trace(value, sinkKind, nil) != nil {
			inputs = append(inputs, value)
		}
	}
	return len(inputs) > 0 && !slices.ContainsFunc(inputs, func(value *ast.Node) bool {
		return !(taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
			return truth && validatesValue(strip(condition), value, kinds, []string{"boolean", "throws"}, context)
		}) || precededByAssertion(sink, value, kinds, context))
	})
}

var hostFields = map[string]bool{"hostname": true, "host": true, "origin": true}
var urlValueProperties = map[string]bool{
	"hostname": true, "host": true, "origin": true, "href": true, "protocol": true, "port": true, "pathname": true,
	"search": true, "hash": true,
}

func isNonEscapingUrlRead(node *ast.Node, typeChecker *checker.Checker) bool {
	parent := tsx.Parent(node)
	if ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == node {
		if urlValueProperties[parent.Name().Text()] {
			return true
		}
		call := tsx.Parent(parent)
		return parent.Name().Text() == "toString" &&
			ast.IsCallExpression(call) &&
			tsx.Unreparse(call.Expression()) == parent &&
			len(tsx.Arguments(call)) == 0
	}
	if ast.IsCallExpression(parent) && len(tsx.Arguments(parent)) == 1 && argumentAt(parent, 0) == node &&
		coresyntaxast.IsUnshadowedGlobal(strip(parent.Expression()), "String", typeChecker) {
		return true
	}
	return ast.IsTemplateSpan(parent) && tsx.Unreparse(parent.Expression()) == node
}

// UrlReferenceEscapes is urlReferenceEscapes.
func UrlReferenceEscapes(sink *ast.Node, target *ast.Node, typeChecker *checker.Checker) bool {
	scope := secmisc.ScopeOf(sink)
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(target); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	scopeFile := ast.GetSourceFileOfNode(scope)
	if declaration == nil || ast.GetSourceFileOfNode(declaration) != scopeFile ||
		tsx.Start(scopeFile, declaration) < tsx.Start(scopeFile, scope) || declaration.End() > scope.End() {
		return true
	}
	declaredName := declaration.Name()
	sinkStart := tsx.Start(scopeFile, sink)
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if tsx.Start(scopeFile, node) >= sinkStart {
			return false
		}
		if node != declaredName && ast.IsIdentifier(node) && secmisc.SameValue(node, target, typeChecker) {
			return !isNonEscapingUrlRead(node, typeChecker)
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}

func unwrapUrlString(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := strip(expression)
	if ast.IsPropertyAccessExpression(value) && value.Name().Text() == "href" {
		return tsx.Unreparse(value.Expression())
	}
	if ast.IsCallExpression(value) {
		callee := strip(value.Expression())
		arguments := tsx.Arguments(value)
		if len(arguments) == 0 && ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "toString" {
			return tsx.Unreparse(callee.Expression())
		}
		if len(arguments) == 1 && coresyntaxast.IsUnshadowedGlobal(callee, "String", typeChecker) {
			return tsx.Unreparse(arguments[0])
		}
	}
	if ast.IsTemplateExpression(value) {
		template := value.AsTemplateExpression()
		if template.Head.Text() == "" && len(template.TemplateSpans.Nodes) == 1 &&
			template.TemplateSpans.Nodes[0].AsTemplateSpan().Literal.Text() == "" {
			return tsx.Unreparse(template.TemplateSpans.Nodes[0].AsTemplateSpan().Expression)
		}
	}
	return expression
}

// IsAllowedHost is isAllowedHost.
func IsAllowedHost(sink *ast.Node, expression *ast.Node, context *model.SecurityRuleContext, hostOnly bool, acceptsCollection func(condition *ast.Node, checker *checker.Checker) bool) bool {
	typeChecker := context.Checker
	subject := expression
	if !hostOnly {
		subject = unwrapUrlString(expression, typeChecker)
	}
	target := secmisc.StableIdentifier(subject, sink, typeChecker, !hostOnly)
	if target == nil {
		return false
	}
	if !hostOnly {
		var parsed *ast.Node
		if declaration := secmisc.ConstantDeclaration(target, typeChecker); declaration != nil {
			parsed = strip(declaration.Initializer())
		}
		if parsed == nil || !ast.IsNewExpression(parsed) ||
			!taintpath.IsUrlConstructor(strip(parsed.Expression()), typeChecker, "URL") ||
			UrlReferenceEscapes(sink, target, typeChecker) {
			return false
		}
	}
	matches := func(node *ast.Node) bool {
		if hostOnly {
			return secmisc.SameValue(node, target, typeChecker)
		}
		property := strip(node)
		return ast.IsPropertyAccessExpression(property) &&
			hostFields[property.Name().Text()] &&
			secmisc.SameValue(property.Expression(), target, typeChecker)
	}
	return taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
		if ast.IsCallExpression(condition) && acceptsCollection != nil && !acceptsCollection(condition, typeChecker) {
			return false
		}
		return CheckedAgainstLiteral(condition, truth, matches, typeChecker)
	})
}

// isHttpsOriginText is `URL.parse(text)?.protocol === 'https:' && url.origin === text`: the text is an https origin
// already in the form the WHATWG URL parser serialises it.
// TODO(F-jskit): a WHATWG URL parser (the foundation declined one); this accepts the canonical spellings of a
// lower-case ASCII host, a dotted-decimal IPv4 address or a bracketed IPv6 address, with a non-default port.
func isHttpsOriginText(text string) bool {
	authority, found := strings.CutPrefix(text, "https://")
	if !found || authority == "" {
		return false
	}
	host := authority
	if strings.HasPrefix(authority, "[") {
		closing := strings.Index(authority, "]")
		if closing < 0 {
			return false
		}
		host = authority[:closing+1]
		authority = authority[closing+1:]
		address, err := netip.ParseAddr(host[1 : len(host)-1])
		if err != nil || !address.Is6() || address.Is4In6() || address.Zone() != "" || address.String() != host[1:len(host)-1] {
			return false
		}
	} else if colon := strings.Index(authority, ":"); colon >= 0 {
		host, authority = authority[:colon], authority[colon:]
	} else {
		authority = ""
	}
	if authority != "" {
		port, found := strings.CutPrefix(authority, ":")
		number, err := strconv.Atoi(port)
		if !found || err != nil || strconv.Itoa(number) != port || number > 65535 || number == 443 {
			return false
		}
	}
	return isCanonicalHostname(host)
}

var hostLabel = jsre.MustCompile(`^[a-z0-9_-]+$`, "")
var allDigits = jsre.MustCompile(`^[0-9]+$`, "")

func isCanonicalHostname(host string) bool {
	if strings.HasPrefix(host, "[") {
		return true
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !hostLabel.Test(label) {
			return false
		}
	}
	if !allDigits.Test(labels[len(labels)-1]) {
		return true
	}
	// An address whose last label is a number is read as IPv4 and written back as four plain decimal numbers.
	if len(labels) != 4 {
		return false
	}
	for _, label := range labels {
		number, err := strconv.Atoi(label)
		if err != nil || number > 255 || strconv.Itoa(number) != label {
			return false
		}
	}
	return true
}

func isHttpsOriginList(expression *ast.Node) bool {
	list := strip(expression)
	if !ast.IsArrayLiteralExpression(list) || len(list.Elements()) == 0 {
		return false
	}
	return !slices.ContainsFunc(list.Elements(), func(entry *ast.Node) bool {
		return !ast.IsStringLiteralLike(entry) || !isHttpsOriginText(entry.Text())
	})
}

func localOriginPredicate(condition *ast.Node, target *ast.Node, typeChecker *checker.Checker) bool {
	callee := strip(condition.Expression())
	if !ast.IsIdentifier(callee) || !secmisc.SameValue(argumentAt(condition, 0), target, typeChecker) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(callee)
	if symbol == nil {
		return false
	}
	helper := symbol.ValueDeclaration
	if helper == nil || !ast.IsFunctionDeclaration(helper) || len(tsx.Parameters(helper)) != 1 || helper.Body() == nil {
		return false
	}
	if helper.AsFunctionDeclaration().AsteriskToken != nil || ast.GetCombinedModifierFlags(helper)&ast.ModifierFlagsAsync != 0 {
		return false
	}
	if taintpath.IsReassigned(ast.GetSourceFileOfNode(condition).AsNode(), symbol, typeChecker, false, nil) {
		return false
	}
	parameter := tsx.Parameters(helper)[0].Name()
	if !ast.IsIdentifier(parameter) {
		return false
	}
	statements := tsx.Statements(helper.Body())
	if len(statements) == 0 || !ast.IsReturnStatement(statements[len(statements)-1]) {
		return false
	}
	membership := secmisc.RequestTargetHelpersMethodCall(strip(statements[len(statements)-1].Expression()), "includes")
	if membership == nil || !secmisc.SameValue(argumentAt(membership.Call, 0), parameter, typeChecker) {
		return false
	}
	if len(statements) == 1 {
		return isHttpsOriginList(membership.Receiver)
	}
	first := statements[0]
	if len(statements) != 2 || !ast.IsVariableStatement(first) {
		return false
	}
	receiver := strip(membership.Receiver)
	if !ast.IsIdentifier(receiver) {
		return false
	}
	declaration := secmisc.ConstantDeclaration(receiver, typeChecker)
	declarations := first.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	return declaration != nil && declaration.Initializer() != nil &&
		len(declarations) == 1 && declarations[0] == declaration &&
		isHttpsOriginList(declaration.Initializer())
}

// IsAllowedOriginPrefix is isAllowedOriginPrefix.
func IsAllowedOriginPrefix(sink *ast.Node, expression *ast.Node, typeChecker *checker.Checker) bool {
	resolved := strip(expression)
	target := resolved
	if ast.IsIdentifier(resolved) {
		target = nil
		if declaration := secmisc.ConstantDeclaration(resolved, typeChecker); declaration != nil {
			target = strip(declaration.Initializer())
		}
	}
	if target == nil || !ast.IsTemplateExpression(target) {
		return false
	}
	template := target.AsTemplateExpression()
	if template.Head.Text() != "" || len(template.TemplateSpans.Nodes) != 1 {
		return false
	}
	span := template.TemplateSpans.Nodes[0].AsTemplateSpan()
	if !strings.HasPrefix(span.Literal.Text(), "/") {
		return false
	}
	originValue := strip(span.Expression)
	if !ast.IsIdentifier(originValue) {
		return false
	}
	originSymbol := typeChecker.GetSymbolAtLocation(originValue)
	var originDeclaration *ast.Node
	if originSymbol != nil {
		originDeclaration = originSymbol.ValueDeclaration
	}
	var binding *ast.Node
	if originDeclaration != nil && ast.IsBindingElement(originDeclaration) {
		binding = tsx.FindAncestor(originDeclaration, ast.IsVariableDeclaration)
	}
	var originScope *ast.Node
	if originDeclaration != nil {
		originScope = secmisc.ScopeOf(originDeclaration)
	}
	sinkScope := secmisc.ScopeOf(sink)
	origin := secmisc.StableIdentifier(originValue, sink, typeChecker, false)
	if origin == nil && originSymbol != nil && binding != nil &&
		binding.Parent.Flags&ast.NodeFlagsConst != 0 &&
		!taintpath.IsReassigned(sinkScope, originSymbol, typeChecker, false, nil) &&
		(originScope == nil || originScope == sinkScope || !taintpath.IsReassigned(originScope, originSymbol, typeChecker, false, nil)) {
		origin = originValue
	}
	return origin != nil && taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
		if !truth || !ast.IsCallExpression(condition) || len(tsx.Arguments(condition)) != 1 {
			return false
		}
		list := secmisc.RequestTargetHelpersMethodCall(condition, "includes")
		return (list != nil && secmisc.SameValue(argumentAt(condition, 0), origin, typeChecker) && isHttpsOriginList(list.Receiver)) ||
			localOriginPredicate(condition, origin, typeChecker)
	})
}

// Reject characters the URL parser treats as alternate separators or removes before interpreting the path.
var redirectSeparatorBody = jsre.MustCompile(`^(?:\\[\\trn])+$`, "")
var redirectSeparatorEscape = jsre.MustCompile(`\\[\\trn]`, "g")

func rejectsRedirectSeparators(pattern string) bool {
	if !strings.HasPrefix(pattern, "/[") || !strings.HasSuffix(pattern, "]/") || len(pattern) < 4 {
		return false
	}
	body := pattern[2 : len(pattern)-2]
	if !redirectSeparatorBody.Test(body) {
		return false
	}
	escapes := map[string]bool{}
	for _, match := range redirectSeparatorEscape.All(body) {
		escape, _ := match.Group(0)
		escapes[escape] = true
	}
	return len(escapes) == 4
}

// A guard reads the redirect target when it names the same const or parameter, or the same property chain on a root
// that nothing reassigns, writes a property of or hands to a call before the redirect. nil when the TypeScript returns
// undefined.
func targetMatcher(sink *ast.Node, expression *ast.Node, typeChecker *checker.Checker) func(node *ast.Node) bool {
	if target := secmisc.StableIdentifier(expression, sink, typeChecker, false); target != nil {
		return func(node *ast.Node) bool { return secmisc.SameValue(node, target, typeChecker) }
	}
	chain := secmisc.MemberChain(expression)
	if chain == nil {
		return nil
	}
	root := secmisc.StableIdentifier(chain.Root, sink, typeChecker, true)
	if root == nil || secmisc.PassesChainOwner(secmisc.ScopeOf(sink), *chain, func(node *ast.Node) bool {
		return secmisc.SameValue(node, root, typeChecker)
	}) {
		return nil
	}
	return func(node *ast.Node) bool {
		candidate := secmisc.MemberChain(node)
		return candidate != nil && secmisc.SamePath(candidate.Path, chain.Path) && secmisc.SameValue(candidate.Root, root, typeChecker)
	}
}

// IsRelativeRedirect is isRelativeRedirect.
func IsRelativeRedirect(sink *ast.Node, expression *ast.Node, context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	matches := targetMatcher(sink, expression, typeChecker)
	if matches == nil {
		return false
	}
	if taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
		return CheckedAgainstLiteral(condition, truth, matches, typeChecker)
	}) {
		return true
	}
	prefix := func(condition *ast.Node, expected string) bool {
		found := secmisc.RequestTargetHelpersMethodCall(condition, "startsWith")
		if found == nil {
			return false
		}
		value := strip(argumentAt(found.Call, 0))
		return ast.IsStringLiteralLike(value) && value.Text() == expected && matches(found.Receiver)
	}
	unsafeSeparator := func(condition *ast.Node) bool {
		found := secmisc.RequestTargetHelpersMethodCall(condition, "test")
		if found == nil {
			return false
		}
		pattern := strip(found.Receiver)
		return ast.IsRegularExpressionLiteral(pattern) &&
			rejectsRedirectSeparators(pattern.Text()) &&
			matches(argumentAt(found.Call, 0))
	}
	return taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool { return truth && prefix(condition, "/") }) &&
		taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool { return !truth && prefix(condition, "//") }) &&
		taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool { return !truth && unsafeSeparator(condition) })
}
