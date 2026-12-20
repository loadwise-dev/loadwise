// Port of lib/maintainability/analysis/jsx-factories.ts.
package maintanalysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var jsxRuntimeClassic = jsre.MustCompile(`@jsxRuntime\s+classic`, "i")
var jsxPragma = jsre.MustCompile(`@jsx\s+([\w$]+)`, "i")
var jsxFragPragma = jsre.MustCompile(`@jsxFrag\s+([\w$]+)`, "i")

// firstDotSegment is options.jsxFactory?.split('.')[0]. typescript-go has no undefined for these options: the empty
// string stands for unset.
func firstDotSegment(factory string) string {
	return strings.SplitN(factory, ".", 2)[0]
}

// JsxFactoryNames: explicit per-file factories can keep imports live even with an automatic JSX runtime.
func JsxFactoryNames(sourceFile *ast.SourceFile, options *core.CompilerOptions, hasFragment bool) *jskit.Set[string] {
	header := sourceFile.Text()[:tsx.Start(sourceFile, sourceFile.AsNode())]
	names := jskit.NewSet[string]()
	var jsx core.JsxEmit
	var jsxFactory, jsxFragmentFactory string
	if options != nil {
		jsx, jsxFactory, jsxFragmentFactory = options.Jsx, options.JsxFactory, options.JsxFragmentFactory
	}
	automatic := jsx == core.JsxEmitReactJSX || jsx == core.JsxEmitReactJSXDev
	classic := !automatic || jsxRuntimeClassic.Test(header)
	factory := ""
	if match := jsxPragma.Exec(header); match != nil {
		factory, _ = match.Group(1)
	} else if classic {
		if jsxFactory != "" {
			factory = firstDotSegment(jsxFactory)
		} else {
			factory = "React"
		}
	}
	if factory != "" {
		names.Add(factory)
	}
	if hasFragment {
		fragment := ""
		if match := jsxFragPragma.Exec(header); match != nil {
			fragment, _ = match.Group(1)
		} else if classic && jsxFragmentFactory != "" {
			fragment = firstDotSegment(jsxFragmentFactory)
		}
		if fragment != "" {
			names.Add(fragment)
		}
	}
	return names
}
