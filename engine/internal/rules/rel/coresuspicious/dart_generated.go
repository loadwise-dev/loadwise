package coresuspicious

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	dartJump    = jsre.MustCompile(`^\$async\$goto\s*=\s*[0-9]+;$`, "")
	dartCleanup = jsre.MustCompile(`^\$async\$(?:handler\s*=\s*[0-9]+|next\.push\([0-9]+\));$`, "")
)

// dart2js can leave a join or implicit return after an async state has exited.
// Require the complete remainder to be compiler bookkeeping.
func dartAsyncRemainder(node *ast.Node, run *unreachableRunResult) bool {
	if node.Kind != ast.KindCaseClause || expressionOf(node).Kind != ast.KindNumericLiteral {
		return false
	}
	selection := tsx.Parent(tsx.Parent(node))
	if !isKind(selection, ast.KindSwitchStatement) || !isIdentifierNamed(expressionOf(selection), "$async$goto") {
		return false
	}
	file := ast.GetSourceFileOfNode(node)
	statement := tsx.FindAncestor(node, func(parent *ast.Node) bool {
		return tsx.Parent(parent) == file.AsNode()
	})
	if !sharedmisc.IsDartProgram(file, statement) {
		return false
	}
	tail := run.unreachable
	if ast.IsThrowStatement(run.exit) {
		return len(tail) == 1 && tsx.Text(file, tail[0]) == "return P._asyncReturn(null, $async$completer);"
	}
	if !isCaseClauseBreak(run.exit) || !dartJump.Test(tsx.Text(file, last(tail))) {
		return false
	}
	return len(tail) == 1 || len(tail) == 2 && dartCleanup.Test(tsx.Text(file, tail[0]))
}
