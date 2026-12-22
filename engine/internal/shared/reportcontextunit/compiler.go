// Port of lib/shared/analysis/compiler.ts.
package reportcontextunit

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// The TypeScript module selects one of two compilers (bundled or native) at run time and swaps its `ts` binding in
// `withSyntax`. The Go engine always runs on typescript-go, so `ts`, `loadSyntax` and `selectNativeSyntax` have no
// counterpart: callers use the typescript-go packages (`ast`, `scanner`, `core`) directly.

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
