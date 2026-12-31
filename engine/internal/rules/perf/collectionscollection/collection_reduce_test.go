package collectionscollection

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func reducerExpression(text string) *ast.Node {
	const name = "/reduce.ts"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, text, core.ScriptKindTS)
	return file.Statements.Nodes[0].Expression()
}

func TestShortListArgument(t *testing.T) {
	for _, example := range []struct {
		input string
		want  bool
	}{
		{"[]", true}, {"([1, 2] as const)", true}, {"[" + strings.Repeat("0,", 16) + "]", true},
		{"[" + strings.Repeat("0,", 17) + "]", false}, {"[...values]", false}, {"values", false},
	} {
		if got := isShortListArgument(reducerExpression(example.input)); got != example.want {
			t.Errorf("isShortListArgument(%s) = %v", example.input, got)
		}
	}
}

func TestReducerBranchExits(t *testing.T) {
	for _, example := range []struct {
		body string
		want bool
	}{
		{"", false}, {"if (ok) return a", false}, {"if (ok) return a; else {throw error}", true},
		{"log(); return a", true}, {"return a; log()", false}, {"{if(ok) throw error; else return b}", true},
	} {
		callback := reducerExpression("a => {" + example.body + "}")
		if got := exitsReducer(callback.Body()); got != example.want {
			t.Errorf("exitsReducer(%q) = %v", example.body, got)
		}
	}
}

func TestReduceUIModulePattern(t *testing.T) {
	for _, example := range []struct {
		file string
		want bool
	}{
		{"apps/dashboard/a.ts", true}, {`C:\ADMIN\Dashboard\list.ts`, true}, {"/components/list.ts", true},
		{"root/workflow-editor/view.ts", true}, {"/notcomponents/list.ts", false}, {"components.ts", false},
	} {
		if got := reduceUIModulePattern.Test(example.file); got != example.want {
			t.Errorf("reduceUIModulePattern.Test(%q) = %v", example.file, got)
		}
	}
}

func TestCyclesIndex(t *testing.T) {
	examples := []struct {
		key  string
		want bool
	}{
		{"index % 1", true}, {"index % 8", true}, {"index % 0x8", true}, {"index % 8e0", true},
		{"index % 9", false}, {"index % 2.5", false}, {"index % 0", false}, {"index % -2", false},
		{"item % 3", false}, {"index + 2", false}, {"index % limit", false},
	}
	var input strings.Builder
	for _, example := range examples {
		input.WriteString("(acc, item, index) => " + example.key + ";\n")
	}
	statements, typeChecker := reducerStatements(t, input.String())
	if len(statements) != len(examples) {
		t.Fatalf("parsed %d callbacks, want %d", len(statements), len(examples))
	}
	for index, example := range examples {
		callback := statements[index].Expression()
		if got := cyclesIndex(directReducerBody(callback), tsx.Parameters(callback)[2], typeChecker); got != example.want {
			t.Errorf("cyclesIndex(%q) = %v", example.key, got)
		}
	}
}

func reducerStatements(t *testing.T, text string) ([]*ast.Node, *checker.Checker) {
	t.Helper()
	const path = "/repo/reduce.ts"
	fileSystem := vfstest.FromMap(map[string]string{path: text}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	// WrittenBindings keeps its per-checker state on the tracked engine program.
	job := &rule.Program{TS: program, Checker: typeChecker, Options: program.Options()}
	t.Cleanup(job.Track())
	return program.GetSourceFile(path).Statements.Nodes, typeChecker
}

func TestReturnedCopiesPreserveOrder(t *testing.T) {
	statements, typeChecker := reducerStatements(t, `
 (acc, item, index) => {
   if (index === 0) return [...acc, "once"];
   const nested = () => { return [...acc, "nested"]; };
   if (item.blank) return [...acc, ...[]];
   if (item.ok) return [...acc, "first"];
   return item.active ? [...acc, "second"] : [...acc, "third"];
 };
 (acc, item, index) => {
   if (index !== 4) {if (item.ok) return acc; else throw item;}
   return [...acc, item];
 };
 `)
	copies := returnedCopies(statements[0].Expression(), typeChecker)
	want := []string{"first", "second", "third"}
	if len(copies) != len(want) {
		t.Fatalf("got %d returned copies, want %d", len(copies), len(want))
	}
	for index, copied := range copies {
		if got := tsx.Parent(copied).Elements()[1].Text(); got != want[index] {
			t.Errorf("copy %d = %q, want %q", index, got, want[index])
		}
	}
	if copies := returnedCopies(statements[1].Expression(), typeChecker); len(copies) != 0 {
		t.Errorf("got %d copies after single index guard", len(copies))
	}
}

func TestFiniteLiteralDomain(t *testing.T) {
	statements, typeChecker := reducerStatements(t, `(key: 'a' | 1, name: string) => key;`)
	parameters := tsx.Parameters(statements[0].Expression())
	keyType := typeChecker.GetTypeAtLocation(parameters[0])
	if !finiteLiteralDomain(keyType, 2) || finiteLiteralDomain(keyType, 1) {
		t.Error("expected two alternatives for literal union")
	}
	if finiteLiteralDomain(typeChecker.GetTypeAtLocation(parameters[1]), 2) {
		t.Error("string is unbounded")
	}
}

func TestInstanceRowMethodPrefix(t *testing.T) {
	statements, typeChecker := reducerStatements(t, `
interface Array<T> {length: number; [index: number]: T;}
interface Row { values(): number[]; unknown(): any; }
declare const other: Row;
class Table {
  rows: Row[];
  flatten() {
    this.rows.reduce((acc: number[], row: Row) => acc.concat(row.values()), []);
    this.rows.reduce((acc: number[], row: Row) => acc.concat(other.values()), []);
    this.rows.reduce((acc: number[], row: Row) => acc.concat(row.unknown()), []);
  }
}`)
	var results []bool
	tsx.ForEachDescendant(statements[3], func(node *ast.Node) {
		if !ast.IsExpressionStatement(node) {
			return
		}
		call := node.Expression()
		arguments := tsx.Arguments(call)
		callback := arguments[0]
		copySite := callback.Body().Expression().Expression()
		results = append(results, copiesArrayPrefix(call.Expression().Expression(), arguments[1], callback, copySite, typeChecker))
	})
	if len(results) != 3 || !results[0] || results[1] || results[2] {
		t.Errorf("instance row methods = %v, want [true false false]", results)
	}
}

func TestCopiesArrayPrefix(t *testing.T) {
	examples := []struct {
		reducer string
		want    bool
	}{
		{"(acc, item) => [...acc, item]", true},
		{"(acc, item) => item.ok ? [...acc, item] : acc", true},
		{"(acc, item) => { if (!item.ok) return acc; return acc.concat([item]); }", true},
		{"(acc, item) => { if (item.ok) return [...acc, item]; return []; }", false},
		{"(acc, item) => { acc.length = 0; return [...acc, item]; }", false},
		{"(acc, item) => { mutate(acc); return [...acc, item]; }", false},
		{"(acc, item) => { if (item.ok) return [...acc, item]; }", false},
		{"(acc, item) => [...acc, ...config]", false},
		{"(acc, item) => acc.concat(item.children)", false},
		{"(acc, item) => [...item, ...acc]", false},
	}
	var source strings.Builder
	source.WriteString("interface Array<T> {length: number; [index: number]: T;} declare const rows: number[];\n")
	for _, example := range examples {
		source.WriteString("rows.reduce(" + example.reducer + ", []);\n")
	}
	statements, typeChecker := reducerStatements(t, source.String())
	for index, example := range examples {
		call := statements[index+2].Expression()
		arguments := tsx.Arguments(call)
		callback := arguments[0]
		var copySite *ast.Node
		tsx.ForEachDescendant(callback.Body(), func(node *ast.Node) {
			if ast.IsIdentifier(node) && node.Text() == "acc" {
				parent := tsx.Parent(node)
				if ast.IsSpreadElement(parent) {
					copySite = parent
				} else if ast.IsPropertyAccessExpression(parent) && parent.Name().Text() == "concat" {
					copySite = node
				}
			}
		})
		if copySite == nil {
			t.Fatalf("missing copy in %s", example.reducer)
		}
		if got := copiesArrayPrefix(call.Expression().Expression(), arguments[1], callback, copySite, typeChecker); got != example.want {
			t.Errorf("%s: copiesArrayPrefix = %t, want %t", example.reducer, got, example.want)
		}
	}
}
