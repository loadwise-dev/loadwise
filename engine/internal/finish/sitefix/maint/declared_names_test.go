package maint

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// descendants are the nodes of the file and nil, the "nothing is left out" a caller may pass.
func descendants(source *ast.SourceFile) []*ast.Node {
	nodes := []*ast.Node{nil}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		nodes = append(nodes, node)
		forEachChild(node, visit)
	}
	visit(source.AsNode())
	return nodes
}

func TestDeclaredNamesAnswerAsTheWalkOfTheFileDoes(t *testing.T) {
	cases := []struct {
		file, text string
		// indexed: the file is answered from the names read once.
		indexed bool
	}{
		{file: "a.ts", indexed: true, text: "import defaultName, { named as renamed } from \"m\";\nimport * as space from \"n\";\n" +
			"const { picked, deep: [inner] } = load();\n" +
			"function outer(parameter: number) { const local = 1; function nested(local: string) {} return class Inner {}; }\n" +
			"enum Kind { A }\nclass Shape { method(argument) { const local = 2; } }\n" +
			"const expression = function inner() {};\nfunction outer2() { const picked = 1; }\n"},
		{file: "a.js", text: "const cast = /** @type {Shape} */ (function hidden(parameter) { const local = 1; });\nfunction outer(local) {}\n"},
	}
	for _, testCase := range cases {
		source := sitefix.NewFile(testCase.file, "/"+testCase.file, testCase.text, nil).Source
		fixes := newRun(nil, Options{})
		names := []string{"missing"}
		for _, node := range descendants(source)[1:] {
			if name, binds := boundName(node); binds {
				names = append(names, name)
			}
		}
		for _, except := range descendants(source) {
			for _, name := range names {
				if got, want := fixes.bindingDeclared(source, name, except), bindingDeclaredByWalk(source, name, except); got != want {
					t.Fatalf("%s: %q declared outside %v = %v, the walk says %v", testCase.file, name, except, got, want)
				}
			}
		}
		if indexed := fixes.fileState(source).declared.byName != nil; indexed != testCase.indexed {
			t.Errorf("%s: answered from the names read once = %v, want %v", testCase.file, indexed, testCase.indexed)
		}
	}
}

func TestTheTextOfAFileIsCopiedOnceForAllItsPrograms(t *testing.T) {
	source := sitefix.NewFile("a.ts", "/a.ts", "export const value = 1;\n", nil).Source
	fixes := newRun(nil, Options{})
	first, second := fixes.textBytes(source), fixes.textBytes(source)
	if string(first) != source.Text() {
		t.Fatalf("the bytes are %q, want the text of the file", first)
	}
	if &first[0] != &second[0] {
		t.Error("the text was copied again for the second program")
	}
}
