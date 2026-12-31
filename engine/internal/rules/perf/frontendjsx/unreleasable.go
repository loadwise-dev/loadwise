package frontendjsx

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	discardedHandleProof = "The interval's handle is thrown away, so nothing can clear it."
	unnamedListenerProof = "The listener is a function that no other code can name, so nothing can remove it."
)

var appRootName = jsre.MustCompile(`^(?:_?app|(?:__|\+)?root|_?layout|\+layout|main|providers?|(?:app|root|main|default|global)[-_]?(?:root|shell|layout|component|providers?|container|wrapper))$`, "i")

var timerStarts = jskit.NewSet("setInterval", "setTimeout")

var pageRootCalls = jskit.NewSet("createRoot", "hydrateRoot", "createApp", "createSSRApp")

// LeakProof confirms a leak that nothing can release: the handle is thrown away, or the listener is a function no other
// code can name. It is nil when a release may sit where the rule does not look, and for the application's root component,
// which lives as long as the page.
func LeakProof(node *ast.Node, leak *frontendlifecycle.Leak, context *rule.Context) *rule.Object {
	proof := ""
	switch leak.Release {
	case "clearInterval":
		if kept := handleOf(node, context.Checker); kept != nil && kept.kind == handleDiscarded {
			proof = discardedHandleProof
		}
	case "removeEventListener":
		if isUnreachableListener(node, context.Checker) {
			proof = unnamedListenerProof
		}
	}
	if proof == "" || startsOnlyOnce(node, context.Checker) || ownedByAppRoot(node, context) {
		return nil
	}
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", proof)
}

// startsOnlyOnce: `if (started.current) return; started.current = true;` lets nothing pile up, whether the mark is a ref,
// a flag of the module or the page, or a state.
func startsOnlyOnce(site *ast.Node, typeChecker *checker.Checker) bool {
	hook := tsx.FindAncestor(tsx.Parent(site), ast.IsFunctionLike)
	if hook == nil || hook.Body() == nil {
		return false
	}
	hookMarks := hookMarksOf(hook.Body(), typeChecker)
	return len(hookMarks.marks) > 0 && slices.ContainsFunc(conditionsBefore(site, hook.Body()), hookMarks.readBy)
}

// hookMarks are what a hook body assigns, and which of its conditions read that, kept for all the sites of the hook.
type hookMarks struct {
	marks      map[string]bool
	conditions map[*ast.Node]bool
}

var hookMarksKey = rule.NewKey[map[*ast.Node]*hookMarks]("frontendjsx.hook-marks")

func hookMarksOf(body *ast.Node, typeChecker *checker.Checker) *hookMarks {
	hooks := hookMarksKey.InChecker(typeChecker, func() map[*ast.Node]*hookMarks { return map[*ast.Node]*hookMarks{} })
	if hooks[body] == nil {
		hooks[body] = &hookMarks{marks: marksSetBy(body), conditions: map[*ast.Node]bool{}}
	}
	return hooks[body]
}

func (hook *hookMarks) readBy(condition *ast.Node) bool {
	reads, known := hook.conditions[condition]
	if !known {
		collections.WalkAll(condition, func(node *ast.Node) { reads = reads || hook.marks[nodeText(node)] })
		hook.conditions[condition] = reads
	}
	return reads
}

// marksSetBy holds the text of everything the code assigns. `setStarted(true)` sets `started`.
func marksSetBy(body *ast.Node) map[string]bool {
	marks := map[string]bool{}
	collections.WalkSkippingFunctions(body, func(node *ast.Node) {
		if ast.IsAssignmentExpression(node, false) {
			marks[nodeText(callsyntax.SkipOuterExpressions(node.AsBinaryExpression().Left))] = true
		}
		if !ast.IsCallExpression(node) {
			return
		}
		name, _ := collections.CalleeName(node)
		if state, isSetter := strings.CutPrefix(name, "set"); isSetter && state != "" && !timerStarts.Has(name) {
			marks[strings.ToLower(state[:1])+state[1:]] = true
		}
	})
	return marks
}

// conditionsBefore lists the tests around the site and the earlier ones in the same blocks.
func conditionsBefore(site, body *ast.Node) []*ast.Node {
	var conditions []*ast.Node
	for child := site; child != body; child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		if ast.IsIfStatement(parent) && child != parent.Expression() {
			conditions = append(conditions, parent.Expression())
		}
		if !ast.IsBlock(parent) {
			continue
		}
		for _, statement := range tsx.Statements(parent) {
			if statement == child {
				break
			}
			if ast.IsIfStatement(statement) {
				conditions = append(conditions, statement.Expression())
			}
		}
	}
	return conditions
}

func isUnreachableListener(call *ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 || !isPageTarget(call.Expression()) || !isUnnamedFunction(callsyntax.SkipOuterExpressions(arguments[1])) {
		return false
	}
	if len(arguments) == 2 {
		return true
	}
	// Other options can release the listener, for example through `once` or an abort signal.
	options := frontendlifecycle.ListenerOptions(arguments[2], typeChecker)
	return !frontendlifecycle.ListenerMayRelease(options, typeChecker)
}

// isPageTarget: `window` and `document` outlive every component. LeakOfNode has already proven that they are the globals.
func isPageTarget(callee *ast.Node) bool {
	member := callsyntax.SkipOuterExpressions(callee)
	if !ast.IsPropertyAccessExpression(member) {
		return false
	}
	target := callsyntax.SkipOuterExpressions(member.Expression())
	return ast.IsIdentifier(target) && (target.Text() == "window" || target.Text() == "document")
}

// A function expression with a name, or one that reads `arguments`, can remove itself.
func isUnnamedFunction(handler *ast.Node) bool {
	if ast.IsArrowFunction(handler) {
		return true
	}
	if !ast.IsFunctionExpression(handler) || handler.Name() != nil {
		return false
	}
	readsItself := false
	collections.WalkAll(handler.Body(), func(node *ast.Node) {
		readsItself = readsItself || ast.IsIdentifier(node) && node.Text() == "arguments"
	})
	return !readsItself
}

func ownedByAppRoot(node *ast.Node, context *rule.Context) bool {
	fileName, _, _ := strings.Cut(path.Base(ast.GetSourceFileOfNode(node).FileName()), ".")
	if appRootName.Test(fileName) {
		return true
	}
	namedRoot := tsx.FindAncestor(node, func(ancestor *ast.Node) bool {
		return appRootName.Test(functionName(ancestor))
	}) != nil
	return namedRoot || startsPage(ast.GetSourceFileOfNode(node), context.Checker)
}

// functionName is the name of a function declaration, or of the variable that holds the function; "" for anything else.
func functionName(node *ast.Node) string {
	if ast.IsFunctionDeclaration(node) && node.Name() != nil {
		return node.Name().Text()
	}
	if !ast.IsArrowFunction(node) && !ast.IsFunctionExpression(node) {
		return ""
	}
	holder := tsx.Parent(sharedmisc.OutermostExpression(node))
	if ast.IsVariableDeclaration(holder) && ast.IsIdentifier(holder.Name()) {
		return holder.Name().Text()
	}
	return ""
}

var pageStartsKey = rule.NewKey[map[*ast.SourceFile]bool]("frontendjsx.page-starts")

// startsPage: a file that mounts the application holds the components that live as long as it.
func startsPage(sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	files := pageStartsKey.InChecker(typeChecker, func() map[*ast.SourceFile]bool { return map[*ast.SourceFile]bool{} })
	starts, known := files[sourceFile]
	if known {
		return starts
	}
	collections.WalkAll(sourceFile.AsNode(), func(node *ast.Node) {
		if starts || !ast.IsCallExpression(node) {
			return
		}
		name, _ := collections.CalleeName(node)
		starts = pageRootCalls.Has(name) || name == "render" && strings.HasPrefix(nodeText(node.Expression()), "ReactDOM.")
	})
	files[sourceFile] = starts
	return starts
}
