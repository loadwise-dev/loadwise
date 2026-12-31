// Two ways to keep a request value under a directory besides the resolve-and-compare check:
//
//	if (name.includes('..')) return;             const file = fs.realpathSync(path.resolve(ROOT, name));
//	fs.readFile(path.join(ROOT, name), done);    if (!file.startsWith(ROOT + path.sep)) return;
package requestforgerycollection

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Modules whose `realpath` and `realpathSync` return the resolved path.
var realpathModules = map[string]bool{"fs": true, "fs/promises": true, "fs-extra": true, "graceful-fs": true}

// `value.includes('..')` or `value.indexOf('..') !== -1` is false.
func rejectsParentSegments(condition *ast.Node, truth bool, value *ast.Node, context *model.SecurityRuleContext) bool {
	isParentText := func(call *ast.Node) bool {
		text := strip(astkit.Argument(call, 0))
		return ast.IsStringLiteralLike(text) && text.Text() == ".."
	}
	if found := secmisc.RequestTargetHelpersMethodCall(condition, "includes"); found != nil {
		return !truth && isParentText(found.Call) && queryloopsguard.SameReference(found.Receiver, value, context.Checker)
	}
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	found := secmisc.RequestTargetHelpersMethodCall(strip(tsx.Unreparse(binary.Left)), "indexOf")
	if found == nil || !isParentText(found.Call) || !queryloopsguard.SameReference(found.Receiver, value, context.Checker) {
		return false
	}
	compared := strip(tsx.Unreparse(binary.Right))
	isMinusOne := ast.IsPrefixUnaryExpression(compared) &&
		compared.AsPrefixUnaryExpression().Operator == ast.KindMinusToken &&
		tsx.Text(ast.GetSourceFileOfNode(compared), compared) == "-1"
	isZero := ast.IsNumericLiteral(compared) && compared.Text() == "0"
	switch binary.OperatorToken.Kind {
	case ast.KindEqualsEqualsEqualsToken, ast.KindEqualsEqualsToken:
		return truth && isMinusOne
	case ast.KindExclamationEqualsEqualsToken, ast.KindExclamationEqualsToken, ast.KindGreaterThanToken:
		return !truth && isMinusOne
	case ast.KindGreaterThanEqualsToken:
		return !truth && isZero
	case ast.KindLessThanToken:
		return truth && isZero
	}
	return false
}

// hasNoParentSegments: the value was rewritten into a path without `..`, by removing every `..` or by normalizing it below
// `/`, where `..` has nothing left to climb. `path.normalize(value)` alone keeps the leading ones.
func hasNoParentSegments(argument *ast.Node, context *model.SecurityRuleContext) bool {
	value := strip(argument)
	if ast.IsIdentifier(value) {
		value = strip(sharedmisc.ConstInitializer(value, context.Checker))
	}
	if value == nil || !ast.IsCallExpression(value) {
		return false
	}
	if taintpath.StripsParentSegments(value, context.Checker) {
		return true
	}
	first := strip(astkit.Argument(value, 0))
	if first == nil {
		return false
	}
	if queryloopsguard.PathCall(value, "join", context) {
		return ast.IsStringLiteralLike(first) && first.Text() == "/"
	}
	return queryloopsguard.PathCall(value, "normalize", context) && startsAtRoot(first)
}

// startsAtRoot: `'/' + value` or a template that begins with `/`.
func startsAtRoot(text *ast.Node) bool {
	if ast.IsTemplateExpression(text) {
		return strings.HasPrefix(text.AsTemplateExpression().Head.Text(), "/")
	}
	if !ast.IsBinaryExpression(text) || text.AsBinaryExpression().OperatorToken.Kind != ast.KindPlusToken {
		return false
	}
	left := strip(tsx.Unreparse(text.AsBinaryExpression().Left))
	return ast.IsStringLiteralLike(left) && strings.HasPrefix(left.Text(), "/")
}

// IsJoinedWithoutParentSegments: `path.join(root, value)` where every request value is a whole argument that an
// earlier check found to hold no `..`, or that was rewritten to hold none. `join` keeps even an absolute value below the root, which `resolve` does not. A
// value inside a template or concatenation is not credited: a repeated query parameter arrives as an array, whose
// `includes('..')` compares whole elements, and only a direct argument makes `join` throw on it.
func IsJoinedWithoutParentSegments(sink *ast.Node, expression *ast.Node, context *model.SecurityRuleContext) bool {
	joined := strip(expression)
	if ast.IsIdentifier(joined) {
		joined = strip(sharedmisc.ConstInitializer(joined, context.Checker))
	}
	if !queryloopsguard.PathCall(joined, "join", context) {
		return false
	}
	arguments := tsx.Arguments(joined)
	if len(arguments) < 2 || ast.IsSpreadElement(arguments[0]) || context.Taint.Trace(arguments[0], model.SinkKindPath, nil) != nil {
		return false
	}
	checked := 0
	for _, argument := range arguments[1:] {
		if ast.IsSpreadElement(argument) {
			return false
		}
		if context.Taint.Trace(argument, model.SinkKindPath, nil) == nil {
			continue
		}
		if hasNoParentSegments(argument, context) {
			checked++
			continue
		}
		value := secmisc.StableIdentifier(argument, sink, context.Checker, false)
		if value == nil || !taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
			return rejectsParentSegments(condition, truth, value, context)
		}) {
			return false
		}
		checked++
	}
	return checked > 0
}

func isRealpathCall(node *ast.Node, context *model.SecurityRuleContext) bool {
	if node == nil || !ast.IsCallExpression(node) {
		return false
	}
	library := context.LibraryCall(node)
	if library == nil || library.Module == nil || !realpathModules[*library.Module] {
		return false
	}
	name := library.Method
	if name == nil {
		name = library.Exported
	}
	return name != nil && (*name == "realpath" || *name == "realpathSync")
}

// endsAtDirectory: `root + path.sep`, the same as a template, or a literal such as '/srv/files/', none of which a request
// supplies. The bare root would also admit a sibling such as `/srv/files-private`.
func endsAtDirectory(prefix *ast.Node, context *model.SecurityRuleContext) bool {
	value := strip(prefix)
	if ast.IsStringLiteralLike(value) {
		text := value.Text()
		return len(text) > 1 && strings.HasPrefix(text, "/") && strings.HasSuffix(text, "/")
	}
	var root, separator *ast.Node
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		root, separator = tsx.Unreparse(value.AsBinaryExpression().Left), tsx.Unreparse(value.AsBinaryExpression().Right)
	} else if ast.IsTemplateExpression(value) {
		template := value.AsTemplateExpression()
		spans := template.TemplateSpans.Nodes
		if template.Head.Text() != "" || len(spans) != 2 ||
			spans[0].AsTemplateSpan().Literal.Text() != "" || spans[1].AsTemplateSpan().Literal.Text() != "" {
			return false
		}
		root, separator = tsx.Unreparse(spans[0].AsTemplateSpan().Expression), tsx.Unreparse(spans[1].AsTemplateSpan().Expression)
	} else {
		return false
	}
	return queryloopsguard.IsPathSeparator(separator, context.Checker) && context.Taint.Trace(root, model.SinkKindPath, nil) == nil
}

// isBelowDirectory: `file.startsWith(root + path.sep)`, or `file === root` for the directory itself.
func isBelowDirectory(condition *ast.Node, truth bool, file *ast.Node, context *model.SecurityRuleContext) bool {
	isFile := func(node *ast.Node) bool { return secmisc.SameValue(node, file, context.Checker) }
	if found := secmisc.RequestTargetHelpersMethodCall(condition, "startsWith"); found != nil {
		return truth && isFile(found.Receiver) && endsAtDirectory(astkit.Argument(found.Call, 0), context)
	}
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	equality := ast.KindExclamationEqualsEqualsToken
	if truth {
		equality = ast.KindEqualsEqualsEqualsToken
	}
	return binary.OperatorToken.Kind == equality && isFile(binary.Left) &&
		context.Taint.Trace(tsx.Unreparse(binary.Right), model.SinkKindPath, nil) == nil
}

// isRead is false where the reference only takes part in a comparison, as in `file === root` and
// `file.startsWith(prefix)`.
func isRead(reference *ast.Node) bool {
	parent := tsx.Parent(reference)
	if ast.IsPropertyAccessExpression(parent) {
		return parent.Name().Text() != "startsWith"
	}
	if !ast.IsBinaryExpression(parent) {
		return true
	}
	operator := parent.AsBinaryExpression().OperatorToken.Kind
	return operator != ast.KindEqualsEqualsEqualsToken && operator != ast.KindExclamationEqualsEqualsToken
}

// IsCanonicallyContained: `const file = fs.realpathSync(...)` that is only used once a check found it below a
// directory. The real path has no `..` left and no link to follow, so its text decides where the file is, and the
// lookup itself, which has to run before the check, opens nothing.
func IsCanonicallyContained(call *ast.Node, context *model.SecurityRuleContext) bool {
	if !isRealpathCall(call, context) {
		return false
	}
	declaration := tsx.FindAncestor(call, func(node *ast.Node) bool {
		return ast.IsVariableDeclaration(node) || ast.IsFunctionLike(node)
	})
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || strip(declaration.Initializer()) != call || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	file := secmisc.StableIdentifier(declaration.Name(), call, context.Checker, false)
	if file == nil {
		return false
	}
	reads, unchecked := 0, false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node != file && ast.IsIdentifier(node) && node.Text() == file.Text() && secmisc.SameValue(node, file, context.Checker) && isRead(node) {
			reads++
			unchecked = unchecked || !taintpath.IsGuardedByCondition(node, func(condition *ast.Node, truth bool) bool {
				return isBelowDirectory(condition, truth, file, context)
			})
		}
		tsx.ForEachChild(node, visit)
	}
	visit(secmisc.ScopeOf(call))
	return reads > 0 && !unchecked
}
