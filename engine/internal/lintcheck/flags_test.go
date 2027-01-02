package lintcheck

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These readers can share a parsed tree with the binder. Even parser-only
// bits occupy the same word as flags updated during binding.
func TestConcurrentNodeFlags(t *testing.T) {
	for _, directory := range []string{
		"engine", "tsx", "shared/coresyntaxast", "shared/maint*", "shared/authorship", "shared/sharedmisc", "rules/maint/*", "finish/sitefix", "finish/sitefix/maint",
	} {
		files, err := filepath.Glob(filepath.Join("..", directory, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("listing %s: %v (%d files)", directory, err, len(files))
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			source, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(source, []byte("Flags")) {
				continue
			}
			positions := token.NewFileSet()
			tree, err := parser.ParseFile(positions, file, source, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			ast.PreorderStack(tree, nil, func(node ast.Node, stack []ast.Node) bool {
				field, ok := node.(*ast.SelectorExpr)
				if !ok || field.Sel.Name != "Flags" {
					return true
				}
				// Checker types expose a Flags method and symbols have their own flags.
				if call, ok := stack[len(stack)-1].(*ast.CallExpr); ok && call.Fun == field {
					return true
				}
				if name, ok := field.X.(*ast.Ident); ok && (name.Name == "symbol" || name.Name == "local" || name.Name == "exported") {
					return true
				}
				t.Errorf("%s: use LoadFlags() for concurrent syntax readers", positions.Position(field.Sel.Pos()))
				return true
			})
		}
	}
}
