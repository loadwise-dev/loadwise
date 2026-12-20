package membership

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// isDefaultLibrary is isDefaultLibrary(checker, sourceFile) of lib/shared/analysis/compiler.ts, for the file that
// holds the node.
func isDefaultLibrary(context *rule.Context, node *ast.Node) bool {
	return context.Program.TS.IsSourceFileDefaultLibrary(ast.GetSourceFileOfNode(node).Path())
}
