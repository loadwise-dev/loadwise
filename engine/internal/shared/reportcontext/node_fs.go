package reportcontext

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var processEntriesKey = rule.NewKey[map[string]*ast.Node]("reportcontext.private-process-entries")

// commonJsMainGuard is commonJsMainGuard of lib/performance/request/node-fs.ts: `require.main === module`.
func commonJsMainGuard(test *ast.Node) bool {
	if test.Kind != ast.KindBinaryExpression {
		return false
	}
	binary := test.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return false
	}
	return (isProperty(binary.Left, "require", "main") && isIdentifierNamed(binary.Right, "module")) ||
		(isProperty(binary.Right, "require", "main") && isIdentifierNamed(binary.Left, "module"))
}

// setsProcessStatus is setsProcessStatus of node-fs.ts: `process.exit(…)` or `process.exitCode = …` below the node.
func setsProcessStatus(node *ast.Node) bool {
	if node.Kind == ast.KindCallExpression && isProperty(node.Expression(), "process", "exit") {
		return true
	}
	if node.Kind == ast.KindBinaryExpression {
		binary := node.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindEqualsToken && isProperty(binary.Left, "process", "exitCode") {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, setsProcessStatus)
}

// functionsEndingInProcessExit is functionsEndingInProcessExit of node-fs.ts.
func functionsEndingInProcessExit(file *ast.SourceFile) map[string]bool {
	entries := map[string]bool{}
	for _, item := range file.Statements.Nodes {
		if item.Kind != ast.KindFunctionDeclaration || item.Name() == nil || item.Body() == nil {
			continue
		}
		statements := item.Body().Statements()
		if len(statements) == 0 {
			continue
		}
		last := statements[len(statements)-1]
		if last.Kind == ast.KindExpressionStatement && last.Expression().Kind == ast.KindCallExpression &&
			isProperty(last.Expression().Expression(), "process", "exit") {
			entries[item.Name().Text()] = true
		}
	}
	return entries
}

// processEntryInspector holds the state one privateProcessEntries call threads through its recursion.
type processEntryInspector struct {
	file        *ast.SourceFile
	entries     map[string]*ast.Node
	exitsAtEnd  map[string]bool
	hasExitScan bool
}

// inspect is `inspect(statement, guarded)` of privateProcessEntries.
func (inspector *processEntryInspector) inspect(statement *ast.Node, guarded bool) {
	switch {
	case statement.Kind == ast.KindBlock:
		for _, child := range statement.Statements() {
			inspector.inspect(child, guarded)
		}
	case statement.Kind == ast.KindIfStatement && commonJsMainGuard(statement.Expression()):
		inspector.inspect(statement.AsIfStatement().ThenStatement, true)
	case statement.Kind == ast.KindExpressionStatement:
		inspector.inspectExpression(statement, guarded)
	}
}

func (inspector *processEntryInspector) inspectExpression(statement *ast.Node, guarded bool) {
	outer := skipOuterExpressions(statement.Expression())
	unwrapped := outer
	if outer.Kind == ast.KindVoidExpression || outer.Kind == ast.KindAwaitExpression {
		unwrapped = skipOuterExpressions(outer.Expression())
	}
	if unwrapped.Kind != ast.KindCallExpression {
		return
	}
	call := unwrapped
	callee := call.Expression()
	if callee.Kind == ast.KindPropertyAccessExpression && callee.Name().Text() == "catch" &&
		callee.Expression().Kind == ast.KindCallExpression {
		if !guarded && !anySetsProcessStatus(callArguments(call)) {
			return
		}
		call = callee.Expression()
		// `main().then(() => process.exit(0)).catch(...)`: the entry is the call the chain starts from.
		for isChainLink(call.Expression()) {
			call = call.Expression().Expression()
		}
	} else if !guarded {
		// A CLI can terminate inside main itself, with no top-level catch handler.
		if callee.Kind != ast.KindIdentifier {
			return
		}
		if !inspector.hasExitScan {
			inspector.exitsAtEnd = functionsEndingInProcessExit(inspector.file)
			inspector.hasExitScan = true
		}
		if !inspector.exitsAtEnd[callee.Text()] {
			return
		}
	}
	if name := call.Expression(); name.Kind == ast.KindIdentifier {
		inspector.entries[name.Text()] = name
	}
}

// isChainLink is `callee.then(…)` or `callee.finally(…)` on a call.
func isChainLink(callee *ast.Node) bool {
	return callee.Kind == ast.KindPropertyAccessExpression &&
		(callee.Name().Text() == "then" || callee.Name().Text() == "finally") &&
		callee.Expression().Kind == ast.KindCallExpression
}

func anySetsProcessStatus(nodes []*ast.Node) bool {
	for _, node := range nodes {
		if setsProcessStatus(node) {
			return true
		}
	}
	return false
}

// discardShared is discardShared of privateProcessEntries: shared or exported handlers can serve traffic even if the
// module also invokes them at startup.
func discardShared(entries map[string]*ast.Node, node *ast.Node) {
	if len(entries) == 0 {
		return
	}
	if node.Kind == ast.KindIdentifier {
		if entry, known := entries[node.Text()]; known && entry != node && !isDeclaringName(node) {
			delete(entries, node.Text())
		}
	}
	tsx.ForEachChild(node, func(child *ast.Node) { discardShared(entries, child) })
}

// isDeclaringName is the name of a member access, property assignment or function declaration.
func isDeclaringName(identifier *ast.Node) bool {
	parent := identifier.Parent
	switch parent.Kind {
	case ast.KindPropertyAccessExpression, ast.KindPropertyAssignment, ast.KindFunctionDeclaration:
		return parent.Name() == identifier
	}
	return false
}

// privateProcessEntries is privateProcessEntries of node-fs.ts: the top-level calls that run the module as a process
// entry point, by callee name.
func privateProcessEntries(context *rule.Context) map[string]*ast.Node {
	return processEntriesKey.InFile(context, func() map[string]*ast.Node {
		inspector := &processEntryInspector{file: context.File, entries: map[string]*ast.Node{}}
		for _, statement := range context.File.Statements.Nodes {
			inspector.inspect(statement, false)
		}
		discardShared(inspector.entries, context.File.AsNode())
		return inspector.entries
	})
}
