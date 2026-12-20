// Port of lib/maintainability/types/duplicates.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// Implementation is one function body reduced to its comparison key and where it is declared.
type Implementation struct {
	Key    string
	Line   int
	Column int
}

// ExtractedImplementations is what one source file contributes to duplicate detection, as plain data that can cross a
// thread boundary.
type ExtractedImplementations struct {
	Implementations    []Implementation
	DocumentsReference bool
}

// ImplementationIndex groups identical implementations across files and reports each group once.
type ImplementationIndex interface {
	// AddExtracted takes extracted that may be nil (undefined in TypeScript).
	AddExtracted(relativePath string, extracted *ExtractedImplementations)
	Add(file *ast.SourceFile, relativePath string)
	Findings() []LocatedFinding
}
