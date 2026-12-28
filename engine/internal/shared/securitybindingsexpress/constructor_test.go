package securitybindingsexpress

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestImplementedConstructor(t *testing.T) {
	cases := map[string]bool{
		"class A { constructor() {} }":                                   true,
		"class A { save() {} constructor() {} }":                         true,
		"class A { save() {} }":                                          false,
		"class A { constructor(a: string); constructor(a: unknown) {} }": false,
	}
	for source, expected := range cases {
		project := testprogram.New(t, map[string]string{"a.ts": source})
		class := testprogram.Find(project.File(t, "a.ts"), ast.IsClassDeclaration)

		if actual := implementedConstructor(class) != nil; actual != expected {
			t.Errorf("%s: found %v, want %v", source, actual, expected)
		}
	}
}
