package analysis

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// CanonicalKey is the canonical form of a function that the duplicate-implementation site fix compares; it is false
// once the encoding exceeds its size limit.
func CanonicalKey(file *ast.SourceFile, function *ast.Node, forRewrite bool) (string, bool) {
	return newKeyEncoder(file, forRewrite).canonicalKey(function)
}
