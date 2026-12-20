package analysis

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// CanonicalKey is duplicates.ts canonicalKey(fn, file, forRewrite), which the duplicate-implementation site fix
// compares: false (undefined) once the encoding exceeds its size limit.
func CanonicalKey(file *ast.SourceFile, function *ast.Node, forRewrite bool) (string, bool) {
	return newKeyEncoder(file, forRewrite).canonicalKey(function)
}
