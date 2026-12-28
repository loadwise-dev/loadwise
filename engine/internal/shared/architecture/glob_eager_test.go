package architecture

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestFileMatchLoadGlobEager(t *testing.T) {
	file := parse(t, "import.meta.globEager(['./auth/*.js', '!./auth/skip.js']); import.meta.globLazy('./auth/*.js');")
	var calls []*ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	})
	eager := FileMatchLoad(calls[0], "src/router/router.js", nil)
	if eager.FileMatch == nil || !reflect.DeepEqual(eager.FileMatch.Include, []string{"src/router/auth/*.js"}) ||
		!reflect.DeepEqual(eager.FileMatch.Exclude, []string{"src/router/auth/skip.js"}) {
		t.Errorf("eager = %+v", eager.FileMatch)
	}
	if other := FileMatchLoad(calls[1], "src/router/router.js", nil); other != (FileMatchLoadResult{}) {
		t.Errorf("another function: %+v", other)
	}
}
