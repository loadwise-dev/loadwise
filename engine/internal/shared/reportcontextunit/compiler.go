// Port of lib/shared/analysis/compiler.ts.
package reportcontextunit

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// The TypeScript module selects one of two compilers (bundled or native) at run time and swaps its `ts` binding in
// `withSyntax`. The Go engine always runs on typescript-go, so `ts`, `loadSyntax` and `selectNativeSyntax` have no
// counterpart: callers use the typescript-go packages (`ast`, `scanner`, `core`) directly.

// SyntaxKindSet is syntaxKindSet(read): a set of syntax kinds. The TS builds it lazily once per compiler because the
// same token has different numeric values in the bundled and native compilers; with one compiler the kinds are fixed,
// so the set is built from them directly.
type SyntaxKindSet struct {
	kinds map[ast.Kind]bool
}

// NewSyntaxKindSet is syntaxKindSet(() => kinds).
func NewSyntaxKindSet(kinds ...ast.Kind) *SyntaxKindSet {
	set := &SyntaxKindSet{kinds: make(map[ast.Kind]bool, len(kinds))}
	for _, kind := range kinds {
		set.kinds[kind] = true
	}
	return set
}

// Has is the `has` method of the set.
func (set *SyntaxKindSet) Has(kind ast.Kind) bool {
	return set.kinds[kind]
}

// SyntaxKindMap is syntaxKindMap(read): the same as SyntaxKindSet, for tables that map a token to a value.
type SyntaxKindMap[Value any] struct {
	entries map[ast.Kind]Value
}

// KindEntry is one `[kind, value]` pair of the table a SyntaxKindMap is built from.
type KindEntry[Value any] struct {
	Kind  ast.Kind
	Value Value
}

// NewSyntaxKindMap is syntaxKindMap(() => entries). A later entry for the same kind wins, like `new Map(entries)`.
func NewSyntaxKindMap[Value any](entries ...KindEntry[Value]) *SyntaxKindMap[Value] {
	table := &SyntaxKindMap[Value]{entries: make(map[ast.Kind]Value, len(entries))}
	for _, entry := range entries {
		table.entries[entry.Kind] = entry.Value
	}
	return table
}

// Get is the `get` method of the map; ok is false where the TS returns undefined.
func (table *SyntaxKindMap[Value]) Get(kind ast.Kind) (value Value, ok bool) {
	value, ok = table.entries[kind]
	return value, ok
}

// WithSyntax is withSyntax(chosenSyntax, fn). There is one compiler, so there is nothing to swap and the callback
// runs as it is; the thenable check of the TS guards a Promise result that Go callbacks cannot return.
func WithSyntax[Result any](callback func() Result) Result {
	return callback()
}

// IsDefaultLibrary is isDefaultLibrary(checker, sourceFile). The TS asks the checker adapter first and otherwise
// recognizes the bundled lib files by location; typescript-go's program knows which files it loaded as libraries.
// A file outside every program (a standalone entry) has no program to ask. typescript-go has no `hasNoDefaultLib`
// flag on source files (TypeScript 6 dropped that marker from its lib files as well), so such a file is not a library.
func IsDefaultLibrary(context *rule.Context, sourceFile *ast.SourceFile) bool {
	if context.Program == nil || context.Program.TS == nil {
		return false
	}
	return context.Program.TS.IsSourceFileDefaultLibrary(sourceFile.Path())
}
