package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const scriptWrittenHrefReason = "A script of this page gives this link its destination as the page loads, so what `href` holds here is only its starting value."

// How many calls may lie between the top of a script and the write.
const maxLoadCalls = 3

var cancelsNavigation = regexp.MustCompile(`preventDefault|return\s+false`)
var noDestination = regexp.MustCompile(`(?i)^\s*(?:#|javascript:.*)?\s*$`)

// The `type` of a script that the browser runs. Any other makes it data, a template or a script held back for consent.
var runnableScriptType = regexp.MustCompile(`(?i)^\s*(?:module|(?:text|application)/(?:x-)?(?:java|ecma)script)?\s*$`)

// hrefWrittenOnLoad is true when a script of a plain page assigns a destination to this very anchor without waiting for
// the visitor, and no handler at hand stops the browser from following it.
func hrefWrittenOnLoad(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	hooks := elementWords(element)
	if context.FileSystem == nil || !plainHtmlFile.Test(document.File) || !isAbsolutePath(document.File) ||
		len(hooks) == 0 || cancelsNavigation.MatchString(writtenOrExpression(element, "onclick", document)) {
		return false
	}
	written := false
	for _, script := range hrefScripts(context) {
		mentioned := slices.ContainsFunc(hooks, func(hook string) bool { return strings.Contains(script.source, hook) })
		if !mentioned {
			continue
		}
		// A handler that cancels the click leaves the link an action, whatever its destination says.
		if cancelsNavigation.MatchString(script.source) {
			return false
		}
		gives, clears := script.givesHref(element, context)
		if clears {
			return false
		}
		written = written || gives
	}
	return written
}

type hrefScriptsKey struct{}

type hrefScript struct {
	*pageScript
	writes []nameWrite
	// indexed is false until an anchor asks for the writes.
	indexed bool
}

// hrefScripts are the linked and inline scripts of the page, read once for all its anchors.
func hrefScripts(context *RuleContext) []*hrefScript {
	return context.Document.Memo(hrefScriptsKey{}, func() any {
		var scripts []*hrefScript
		for _, linked := range context.Document.Memo(pageScriptsKey{}, func() any { return readPageScripts(context) }).([]*pageScript) {
			scripts = append(scripts, &hrefScript{pageScript: linked})
		}
		for _, element := range template.WalkElements(context.Document.Roots) {
			if element.TagName != "script" || template.AttributeNamed(element, "src") != nil {
				continue
			}
			if kind, _ := template.StaticAttributeText(element, "type"); runnableScriptType.MatchString(kind) {
				source := inlineScriptText(context.Document, element)
				scripts = append(scripts, &hrefScript{pageScript: &pageScript{line: element.Line, column: element.Column, source: source}})
			}
		}
		return scripts
	}).([]*hrefScript)
}

// index parses an inline script on first use. A script with a syntax error does not run and has no writes.
func (script *hrefScript) index() {
	if script.indexed {
		return
	}
	script.indexed = true
	if script.root == nil {
		parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/page-script", Path: tspath.Path("/page-script")}, script.source, core.ScriptKindJS)
		if parsed == nil || len(parsed.Diagnostics()) != 0 {
			return
		}
		script.root = parsed.AsNode()
	}
	script.writes = hrefWrites(script.root)
}

// givesHref tells whether the script gives the anchor a destination as the page loads, and whether it ever takes it
// away. A script above the anchor runs before the anchor exists, so only a load listener counts there.
func (script *hrefScript) givesHref(anchor *template.MarkupElement, context *RuleContext) (gives, clears bool) {
	if !strings.Contains(script.source, "href") {
		return false, false
	}
	script.index()
	if len(script.writes) == 0 {
		return false, false
	}
	reading := script.read()
	query := &scriptWriteQuery{context: context, element: anchor}
	for _, write := range script.writes {
		target, known := linkTarget(targetReader{reading: reading}, write.target)
		if !known || !selectorMatches(anchor, target.selector) {
			continue
		}
		if !holdsDestination(write.value, reading) {
			return false, true
		}
		gives = gives || target.loop == nil && query.onlyMatch(target.selector) && runsOnLoad(write.expression, reading, !script.runsBefore(anchor), 0)
	}
	return gives, false
}

// holdsDestination is false for a value that is, or falls back to, nothing or a placeholder. nil stands for a removal.
func holdsDestination(value *ast.Node, reading *scriptReading) bool {
	if value == nil {
		return false
	}
	value = ast.SkipOuterExpressions(value, ast.OEKAll)
	switch {
	case ast.IsStringLiteralLike(value):
		return !noDestination.MatchString(value.Text())
	case ast.IsIdentifier(value):
		return value.Text() != "undefined" && !reading.blanks[value.Text()]
	case value.Kind == ast.KindConditionalExpression:
		conditional := value.AsConditionalExpression()
		return holdsDestination(conditional.WhenTrue, reading) && holdsDestination(conditional.WhenFalse, reading)
	case ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind != ast.KindPlusToken:
		return holdsDestination(value.AsBinaryExpression().Right, reading)
	}
	return value.Kind != ast.KindNullKeyword
}

// linkTarget also follows a `let` or `var` that is never assigned again, which holds its element like a constant.
func linkTarget(reader targetReader, expression *ast.Node) (scriptTarget, bool) {
	if ast.IsIdentifier(expression) && !reader.reading.reassigned[expression.Text()] {
		if declaration := declarationOf(expression); declaration != nil && ast.IsVariableDeclaration(declaration) {
			return reader.target(declaration.AsVariableDeclaration().Initializer, 0)
		}
	}
	return reader.target(expression, 0)
}

// hrefWrites are `link.href = address`, `link.setAttribute("href", address)` and, without a value, the removal of it.
func hrefWrites(root *ast.Node) []nameWrite {
	var writes []nameWrite
	add := func(expression, target, value *ast.Node) {
		writes = append(writes, nameWrite{expression: expression, target: target, value: value})
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		switch {
		case ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken:
			binary := node.AsBinaryExpression()
			if ast.IsPropertyAccessExpression(binary.Left) && binary.Left.Name().Text() == "href" {
				add(node, binary.Left.AsPropertyAccessExpression().Expression, binary.Right)
			}
		case ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.AsCallExpression().Expression):
			call := node.AsCallExpression()
			arguments := call.Arguments.Nodes
			target := call.Expression.AsPropertyAccessExpression().Expression
			switch method := scriptCalledName(call); {
			case len(arguments) == 0 || literalText(arguments[0]) != "href":
			case method == "setAttribute" && len(arguments) == 2:
				add(node, target, arguments[1])
			case method == "removeAttribute":
				add(node, target, nil)
			}
		}
		node.ForEachChild(visit)
		return false
	}
	visit(root)
	return writes
}

// runsOnLoad follows the node out of its blocks to the top of the script or to a load listener. A condition, a loop or
// an early return on the way means it may not run.
func runsOnLoad(node *ast.Node, reading *scriptReading, afterAnchor bool, calls int) bool {
	for child := node; child.Parent != nil; child = child.Parent {
		switch parent := child.Parent; {
		case ast.IsSourceFile(parent):
			return afterAnchor
		case parent.Kind == ast.KindExpressionStatement || ast.IsBlock(parent):
		case ast.IsFunctionLike(parent):
			return !loopLeftBefore(parent.Body(), node.Pos()) && functionRunsOnLoad(parent, reading, afterAnchor, calls)
		default:
			return false
		}
	}
	return false
}

func functionRunsOnLoad(function *ast.Node, reading *scriptReading, afterAnchor bool, calls int) bool {
	if calls == maxLoadCalls {
		return false
	}
	if listens := function.Parent; ast.IsCallExpression(listens) {
		// The listener has to be the page's own, added as the page loads: a request the visitor starts has a `load` too.
		return scriptCalledName(listens.AsCallExpression()) == "addEventListener" && runsGivenCallback(listens.AsCallExpression(), function) &&
			runsOnLoad(listens, reading, true, calls+1)
	}
	if !ast.IsFunctionDeclaration(function) || function.Name() == nil {
		return false
	}
	return slices.ContainsFunc(reading.helpers.calls, func(call *ast.Node) bool {
		called := call.AsCallExpression().Expression
		return called.Text() == function.Name().Text() && declarationOf(called) == function && runsOnLoad(call, reading, afterAnchor, calls+1)
	})
}
