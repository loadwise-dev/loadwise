package analysismodule

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ownRequire is a script that brings its own module loader, as the workers of editors do.
var ownRequire = regexp.MustCompile(`\b(?:window|self|globalThis|global|root)\.require\s*=\s*function\b`)

// ownLoaders remembers which sources match ownRequire, because a bundle can hold thousands of calls.
var ownLoaders rule.Memo[*ast.SourceFile, bool]

// projectPathsOf are the project files a computed load can name, as architecture.LoadedPaths gives them.
func projectPathsOf(call *ast.Node, argument *ast.Node, file string, base *string, aliases architecture.AliasPaths) []string {
	source := ast.GetSourceFileOfNode(call)
	if ast.IsIdentifier(tsx.Unreparse(call.Expression())) && ownLoaders.Get(source, func() bool { return ownRequire.MatchString(source.Text()) }) {
		return []string{}
	}
	return architecture.LoadedPaths(argument, file, base, aliases)
}
