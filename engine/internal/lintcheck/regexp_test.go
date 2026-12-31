package lintcheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// A package variable compiled by the standard library is compiled at every start of the engine, whether the run uses
// it or not. internal/lazyregexp compiles at the first match instead.

const lazyRegexpPath = ModulePath + "/internal/lazyregexp"

// importName is the name the file gives to the package, or "" when it does not import it.
func importName(file *ast.File, path string) string {
	for _, imported := range file.Imports {
		if value, err := strconv.Unquote(imported.Path.Value); err != nil || value != path {
			continue
		}
		if imported.Name != nil {
			return imported.Name.Name
		}
		return path[strings.LastIndex(path, "/")+1:]
	}
	return ""
}

// compileCalls visits the calls of name.MustCompile and name.Compile under node, leaving out function bodies, which
// do not run at start.
func compileCalls(node ast.Node, name string, visit func(*ast.CallExpr)) {
	ast.Inspect(node, func(found ast.Node) bool {
		if _, deferred := found.(*ast.FuncLit); deferred {
			return false
		}
		call, isCall := found.(*ast.CallExpr)
		if !isCall {
			return true
		}
		selector, isSelector := call.Fun.(*ast.SelectorExpr)
		if !isSelector || !strings.Contains(selector.Sel.Name, "Compile") {
			return true
		}
		if receiver, isName := selector.X.(*ast.Ident); isName && receiver.Name == name {
			visit(call)
		}
		return true
	})
}

func TestNoPatternIsCompiledAtStart(t *testing.T) {
	root := filepath.Join("..", "..")
	positions := token.NewFileSet()
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() && (entry.Name() == "testdata" || entry.Name() == "tsgo") {
				return filepath.SkipDir
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(positions, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			eager, lazy := importName(file, "regexp"), importName(file, lazyRegexpPath)
			for _, declaration := range file.Decls {
				variables, isVariables := declaration.(*ast.GenDecl)
				if !isVariables || variables.Tok != token.VAR {
					continue
				}
				if eager != "" {
					compileCalls(variables, eager, func(call *ast.CallExpr) {
						t.Errorf("%s: compiles a pattern at start; import internal/lazyregexp as regexp", positions.Position(call.Pos()))
					})
				}
				if lazy == "" {
					continue
				}
				// A lazy pattern that is not valid would only fail at its first match.
				compileCalls(variables, lazy, func(call *ast.CallExpr) {
					literal, isLiteral := call.Args[0].(*ast.BasicLit)
					if !isLiteral {
						return
					}
					pattern, err := strconv.Unquote(literal.Value)
					if err == nil {
						_, err = regexp.Compile(pattern)
					}
					if err != nil {
						t.Errorf("%s: %v", positions.Position(call.Pos()), err)
					}
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
