// Port of lib/maintainability/quality/child-buffer.ts.
package maintanalysis

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// BufferChildren buffers the node's children in forEachChild order into the caller's buffer and returns it; its length
// is the count the TS returns. The TS keeps one module-level buffer (childBuffer) that callers read right after
// bufferChildren; programs run on parallel goroutines here, so the buffer belongs to the caller instead: pass the slice
// returned by the previous call (or nil) and read the children from the result. The buffer is reused, so copy the
// children out before the next call, as the TS callers do.
func BufferChildren(buffer []*ast.Node, node *ast.Node) []*ast.Node {
	buffer = buffer[:0]
	tsx.ForEachChild(node, func(child *ast.Node) { buffer = append(buffer, child) })
	return buffer
}
