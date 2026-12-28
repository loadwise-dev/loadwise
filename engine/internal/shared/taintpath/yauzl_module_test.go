package taintpath

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestOpenedZipModule(t *testing.T) {
	cases := map[string]string{
		"yauzl.open(path, (error: any, zip: any) => { zip; });":     "yauzl",
		"yauzl.open(path, {}, (error: any, zip: any) => { zip; });": "yauzl",
		"yauzl.fromFd(path, (error: any, zip: any) => { zip; });":   "",
		"other.open(path, (error: any, zip: any) => { zip; });":     "",
		"yauzl.open(path, (zip: any) => { zip; });":                 "",
	}
	for call, expected := range cases {
		source := "import * as yauzl from 'yauzl';\nimport * as other from 'other';\ndeclare const path: string;\n" + call
		project := testprogram.New(t, map[string]string{"a.ts": source})
		use := testprogram.Find(project.File(t, "a.ts"), func(node *ast.Node) bool {
			return ast.IsIdentifier(node) && node.Text() == "zip" && ast.IsExpressionStatement(node.Parent)
		})

		if actual := openedZipModule(use, project.Checker); actual != expected {
			t.Errorf("%s: module %q, want %q", call, actual, expected)
		}
	}
}
