package quality

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const loggerFallbackReason = "This call is the fallback for when no logger is given: the other branch of the same condition calls that logger."

// loggerName is `log`, `_logger` or `requestLogger`, but not `blog`, `catalog` or `login`.
var loggerName = regexp.MustCompile(`^(?:\w*_)?(?:[lL]og|[lL]ogger|logging)$|[a-z0-9](?:Log|Logger)$`)

// isLoggerFallback is `if (this.logger) this.logger(x) else console.log(x)`, as a statement or a conditional.
func isLoggerFallback(sourceFile *ast.SourceFile, call *ast.Node) bool {
	parent := tsx.Parent(call)
	if parent == nil {
		return false
	}
	if ast.IsConditionalExpression(parent) {
		conditional := parent.AsConditionalExpression()
		return conditional.WhenFalse == call && callsLogger(sourceFile, conditional.Condition, conditional.WhenTrue)
	}
	if !ast.IsExpressionStatement(parent) {
		return false
	}
	branch := parent
	if block := tsx.Parent(branch); block != nil && ast.IsBlock(block) && len(block.Statements()) == 1 {
		branch = block
	}
	statement := tsx.Parent(branch)
	if statement == nil || !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != branch {
		return false
	}
	return callsLogger(sourceFile, statement.Expression(), statement.AsIfStatement().ThenStatement)
}

// callsLogger is whether the branch calls the very value that the condition asks for, and that value is named as a logger.
func callsLogger(sourceFile *ast.SourceFile, condition, branch *ast.Node) bool {
	wanted := scanner.GetTextOfNode(condition)
	lastName := wanted[strings.LastIndexByte(wanted, '.')+1:]
	if !loggerName.MatchString(lastName) {
		return false
	}
	candidates := []*ast.Node{branch}
	if ast.IsBlock(branch) {
		candidates = branch.Statements()
	}
	return slices.ContainsFunc(candidates, func(candidate *ast.Node) bool {
		if ast.IsExpressionStatement(candidate) {
			candidate = candidate.Expression()
		}
		if !ast.IsCallExpression(candidate) {
			return false
		}
		callee := scanner.GetTextOfNode(candidate.Expression())
		return callee == wanted || strings.HasPrefix(callee, wanted+".")
	})
}
