package requestnode

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// TypeScript's node.modifiers has no modifier for a JSDoc tag, so such a method stays public.
func TestJSDocPrivateTagIsNotAPrivateModifier(t *testing.T) {
	project := testprogram.New(t, map[string]string{"main.js": "class A { /** @private */ load() {} }\n"})
	if isPrivateMethod(testprogram.Find(project.File(t, "main.js"), ast.IsMethodDeclaration)) {
		t.Error("the tagged method counts as private")
	}
}
