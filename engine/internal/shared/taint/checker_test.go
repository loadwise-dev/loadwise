package taint

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// buildProgram makes an in-memory program of one file and tracks it as the engine does.
func buildProgram(t *testing.T, source string) (*ast.SourceFile, *checker.Checker) {
	t.Helper()
	fileSystem := vfstest.FromMap(map[string]string{"/repo/a.ts": source}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{"/repo/a.ts"}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"}),
		Host:           compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	untrack := (&rule.Program{TS: program, Checker: typeChecker}).Track()
	t.Cleanup(untrack)
	return program.GetSourceFile("/repo/a.ts"), typeChecker
}

func descendants(file *ast.SourceFile, kind ast.Kind) []*ast.Node {
	var found []*ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if node.Kind == kind {
			found = append(found, node)
		}
	})
	return found
}

func variableDeclaration(file *ast.SourceFile, name string) *ast.Node {
	for _, declaration := range descendants(file, ast.KindVariableDeclaration) {
		if declaration.Name().Text() == name {
			return declaration
		}
	}
	return nil
}

func TestAssignmentsAndFieldWrites(t *testing.T) {
	file, typeChecker := buildProgram(t, `
let value = 'a';
const record = { name: 'a' };
value = 'b';
value += 'c';
value -= 1;
record.name = 'x';
record['key'] ||= 'y';
(record as any).other = 'z';
record[dynamic()] = 'w';
other = 1;
declare function dynamic(): string;
let other = 0;
`)
	scope := file.AsNode()
	writes := AssignmentsTo(variableDeclaration(file, "value"), scope, typeChecker)
	if len(writes) != 2 {
		t.Fatalf("AssignmentsTo(value) = %d writes, want 2 (`=` and `+=`, not `-=`)", len(writes))
	}
	if writes[0].AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken || writes[1].AsBinaryExpression().OperatorToken.Kind != ast.KindPlusEqualsToken {
		t.Errorf("AssignmentsTo(value) is not in source order")
	}
	if again := AssignmentsTo(variableDeclaration(file, "value"), scope, typeChecker); len(again) != 2 {
		t.Errorf("a second call must answer from the index")
	}
	if got := len(AssignmentsTo(variableDeclaration(file, "other"), scope, typeChecker)); got != 1 {
		t.Errorf("AssignmentsTo(other) = %d, want 1", got)
	}
	fieldWrites := FieldWritesTo(variableDeclaration(file, "record"), scope, typeChecker)
	if len(fieldWrites) != 4 {
		t.Fatalf("FieldWritesTo(record) = %d writes, want 4", len(fieldWrites))
	}
	wantPaths := [][]string{{"name"}, {"key"}, {"other"}, nil}
	for index, write := range fieldWrites {
		if len(write.Path) != 1 {
			t.Fatalf("write %d path length = %d", index, len(write.Path))
		}
		if wantPaths[index] == nil {
			if write.Path[0] != nil {
				t.Errorf("write %d: a computed key has no name", index)
			}
			continue
		}
		if write.Path[0] == nil || *write.Path[0] != wantPaths[index][0] {
			t.Errorf("write %d path = %v, want %v", index, write.Path[0], wantPaths[index])
		}
	}
}

func TestFieldWritesPreserveMemberOrder(t *testing.T) {
	file, typeChecker := buildProgram(t, "const record = {}; record.outer[key].inner = 1;")
	writes := FieldWritesTo(variableDeclaration(file, "record"), file.AsNode(), typeChecker)
	if len(writes) != 1 {
		t.Fatalf("got %d writes, want 1", len(writes))
	}
	path := writes[0].Path
	if len(path) != 3 || path[0] == nil || *path[0] != "outer" || path[1] != nil || path[2] == nil || *path[2] != "inner" {
		t.Fatal("expected outer, computed key, inner")
	}
}

func TestFilenameValidationOfRegexes(t *testing.T) {
	file, typeChecker := buildProgram(t, `
declare const name: string;
const safe = /^[a-z0-9-]+\.(png|jpg)$/i;
const leaked = /^[a-z0-9-]+\.png$/;
leaked.lastIndex = 0;
safe.test(name);
leaked.test(name);
/^[a-z0-9-]+$/.test(name);
/^.+$/.test(name);
other.match(name);
`)
	isSubject := func(node *ast.Node) bool { return ast.IsIdentifier(node) && node.Text() == "name" }
	calls := descendants(file, ast.KindCallExpression)
	want := []string{"true", "false", "true", "false", "nil"}
	for index, call := range calls {
		got := "nil"
		if validation := FilenameValidation(call, isSubject, typeChecker); validation != nil {
			got = map[bool]string{true: "true", false: "false"}[*validation]
		}
		if got != want[index] {
			t.Errorf("FilenameValidation(%s) = %s, want %s", tsx.Text(file, call), got, want[index])
		}
	}
}

func TestUnmodifiedListInitializer(t *testing.T) {
	// `export {}` makes the file a module: a classic script shares its top-level names with other scripts.
	file, typeChecker := buildProgram(t, `export {};
const readOnly = ['a', 'b'];
const pushed = ['a'];
const aliased = ['a'];
const viaString = new Set(['a']);
readOnly.includes('a');
for (const entry of readOnly) entry;
pushed.push('b');
const copy = aliased;
use(readOnly[0], pushed, readOnly.length);
declare function use(...values: unknown[]): void;
`)
	identifier := func(declarationName string) *ast.Node {
		for _, reference := range descendants(file, ast.KindIdentifier) {
			if reference.Text() == declarationName && ast.IsVariableDeclaration(reference.Parent) {
				return reference
			}
		}
		return nil
	}
	for name, wantInitializer := range map[string]bool{"readOnly": true, "pushed": false, "aliased": false, "viaString": true} {
		got := UnmodifiedListInitializer(identifier(name), typeChecker)
		if (got != nil) != wantInitializer {
			t.Errorf("UnmodifiedListInitializer(%s) = %v, want initializer %v", name, got != nil, wantInitializer)
		}
	}
}
