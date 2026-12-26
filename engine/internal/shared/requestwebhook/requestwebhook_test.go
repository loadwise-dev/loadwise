package requestwebhook

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// programFile builds a one-file program without a default library and returns its source file and checker.
func programFile(t *testing.T, text string) (*ast.SourceFile, *checker.Checker) {
	t.Helper()
	const path = "/repo/a.ts"
	fileSystem := vfstest.FromMap(map[string]string{path: text}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	return program.GetSourceFile(path), typeChecker
}

// callArguments lists the first argument of every call statement of the file whose callee is `name`.
func callArguments(file *ast.SourceFile, name string) []*ast.Node {
	arguments := []*ast.Node{}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == name &&
			len(tsx.Arguments(node)) > 0 {
			arguments = append(arguments, tsx.Arguments(node)[0])
		}
	})
	return arguments
}

func nodeTexts(nodes []*ast.Node) string {
	texts := []string{}
	for _, node := range nodes {
		texts = append(texts, nodeText(node))
	}
	return strings.Join(texts, "|")
}

func TestLiteralSliceIndex(t *testing.T) {
	file, _ := programFile(t, `x(1_000); x(-1); x(+2); x(1e999); x(0x10); x("a"); x(-"a"); x(-(3)); x(1.9); x(-1.9);`)
	want := []struct {
		value float64
		ok    bool
	}{{1000, true}, {-1, true}, {2, true}, {0, false}, {16, true}, {0, false}, {0, false}, {-3, true}, {1, true}, {-1, true}}
	arguments := callArguments(file, "x")
	if len(arguments) != len(want) {
		t.Fatalf("got %d arguments", len(arguments))
	}
	for index, argument := range arguments {
		value, ok := literalSliceIndex(argument)
		if ok != want[index].ok || (ok && value != want[index].value) {
			t.Errorf("%s: got %v %v, want %v %v", nodeText(argument), value, ok, want[index].value, want[index].ok)
		}
	}
}

func TestCheapFallbackAndLiteralScalar(t *testing.T) {
	long := strings.Repeat("a", 65)
	file, _ := programFile(t, `f("short"); f("`+long+`"); f({}); f([]); f(null); f(true); f(1); f({ a: 1 }); f(x); f((""));`)
	want := []bool{true, false, true, true, true, true, true, false, false, true}
	for index, argument := range callArguments(file, "f") {
		if got := IsCheapFallback(argument); got != want[index] {
			t.Errorf("IsCheapFallback(%s) = %v", nodeText(argument), got)
		}
	}
	scalars := []bool{true, true, false, false, true, true, true, false, false, false}
	for index, argument := range callArguments(file, "f") {
		if got := IsLiteralScalar(argument); got != scalars[index] {
			t.Errorf("IsLiteralScalar(%s) = %v", nodeText(argument), got)
		}
	}
}

func TestPromiseAllInput(t *testing.T) {
	file, _ := programFile(t, `p(...[a]); p(...[...b]); p(...[a, b]); p(...[,]); p(c); p(...[(d as T)]);`)
	got := []string{}
	for _, argument := range callArguments(file, "p") {
		got = append(got, nodeText(PromiseAllInput(argument)))
	}
	want := []string{"a", "...[...b]", "...[a, b]", "...[,]", "c", "d"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestLiteralItemsKeepSourceOrder(t *testing.T) {
	file, _ := programFile(t, `l([a, [b, ...c], d], (e), [[f]]);`)
	arguments := tsx.Arguments(callArguments(file, "l")[0].Parent)
	if got := nodeTexts(literalItems(arguments)); got != "a|b|d|e|f" {
		t.Errorf("got %s", got)
	}
}

func TestEffectiveArity(t *testing.T) {
	file, _ := programFile(t, `
function a(this: X, one, two, ...rest) {}
function b(one, two = 1, three) {}
function c(one, two, three, four) {}
function d(one, two) {}
`)
	type expectation struct {
		arity int
		stops bool
	}
	// cannotContinueRoute is false for a rest or default parameter whatever the arity, and arity <= 2 otherwise.
	want := map[string]expectation{"a": {2, false}, "b": {1, false}, "c": {4, false}, "d": {2, true}}
	for _, statement := range file.Statements.Nodes {
		name := statement.Name().Text()
		if arity := effectiveArity(statement); arity != want[name].arity {
			t.Errorf("%s: arity %d", name, arity)
		}
		if got := cannotContinueRoute(statement); got != want[name].stops {
			t.Errorf("%s: cannotContinueRoute %v", name, got)
		}
	}
}

func TestIsCountUp(t *testing.T) {
	file, _ := programFile(t, `
for (let i = 0; i < n; i++) {}
for (let i = 0; i < n; ++i) {}
for (let i = 0; i < n; i += 1) {}
for (let i = 0; i < n; i += 2) {}
for (let i = 0; i < n; i--) {}
for (let i = 0; i < n; j++) {}
for (let i = 0; i < n; (i)++) {}
for (let i = 0; i < n;) {}
`)
	want := []bool{true, true, true, false, false, false, false, false}
	for index, statement := range file.Statements.Nodes {
		declarations := statement.Initializer().AsVariableDeclarationList().Declarations.Nodes
		got := isCountUp(statement.AsForStatement().Incrementor, declarations[0].Name())
		if got != want[index] {
			t.Errorf("loop %d: got %v", index, got)
		}
	}
}

func TestEntityParameterIndices(t *testing.T) {
	for _, example := range []struct {
		method   string
		initial  bool
		expected []int
	}{
		{"map", false, []int{0, 2}},
		{"map", true, []int{0, 2}},
		{"reduce", true, []int{1, 3}},
		{"reduceRight", false, []int{0, 1, 3}},
	} {
		got := entityParameterIndices(example.method, example.initial)
		if len(got) != len(example.expected) {
			t.Fatalf("%s: got %v", example.method, got)
		}
		for index := range got {
			if got[index] != example.expected[index] {
				t.Errorf("%s: got %v, want %v", example.method, got, example.expected)
			}
		}
	}
}

// findFirst returns the first node of the file the predicate accepts.
func findFirst(file *ast.SourceFile, predicate func(node *ast.Node) bool) *ast.Node {
	var found *ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if found == nil && predicate(node) {
			found = node
		}
	})
	return found
}

func TestDependsOnIteration(t *testing.T) {
	file, typeChecker := programFile(t, strings.ReplaceAll(`
declare const items: { id: string; name: string }[];
declare const other: string;
for (const item of items) {
  JSON.stringify({ id: item.id });
  JSON.stringify({ fixed: 1 });
  JSON.stringify(item.name ?? "");
  JSON.stringify(other);
  JSON.stringify(BQx-${item.id}BQ);
  JSON.stringify(item.id ? item : null);
}
`, "BQ", "`"))
	loop := findFirst(file, ast.IsForOfStatement)
	var calls []*ast.Node
	tsx.ForEachDescendant(loop, func(node *ast.Node) {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && node.Expression().Name().Text() == "stringify" {
			calls = append(calls, node)
		}
	})
	want := []bool{true, false, true, false, true, true}
	if len(calls) != len(want) {
		t.Fatalf("got %d calls", len(calls))
	}
	for index, call := range calls {
		value := tsx.Arguments(call)[0]
		if got := DependsOnIteration(value, call, loop, typeChecker, EvidenceKindOutput); got != want[index] {
			t.Errorf("%s: got %v", nodeText(call), got)
		}
	}
	// A fresh record built from the item is direct; a record of constants is not.
	direct := []bool{true, false, false, false, false, false}
	for index, call := range calls {
		if got := IsDirectIterationValue(tsx.Arguments(call)[0], loop, typeChecker, nil); got != direct[index] {
			t.Errorf("direct %s: got %v", nodeText(call), got)
		}
	}
}

func TestIsDirectIterationValueRejectsAmbiguousObjects(t *testing.T) {
	file, typeChecker := programFile(t, `
declare const items: { id: string }[];
for (const item of items) {
  v({ a: item.id, a: item.id });
  v({ toJSON: item.id });
  v({ __proto__: item });
  v({ ...item });
  v({ [key]: item.id });
  v({ a: item.id, b: 1 });
  v({ a: 1 });
}
`)
	loop := findFirst(file, ast.IsForOfStatement)
	want := []bool{false, false, false, false, false, true, false}
	for index, argument := range callArguments(file, "v") {
		if got := IsDirectIterationValue(argument, loop, typeChecker, nil); got != want[index] {
			t.Errorf("%s: got %v", nodeText(argument), got)
		}
	}
	// A stream frame also admits arrays, templates and JSON.stringify of a frame, down to the depth limit.
	frameDepth := 0
	frames, frameChecker := programFile(t, "declare const items: string[];\nfor (const item of items) { v([item]); v(`a${item}`); v(JSON.stringify(item)); v([1]); }")
	frameLoop := findFirst(frames, ast.IsForOfStatement)
	wantFrames := []bool{true, true, true, false}
	for index, argument := range callArguments(frames, "v") {
		if got := IsDirectIterationValue(argument, frameLoop, frameChecker, &frameDepth); got != wantFrames[index] {
			t.Errorf("frame %s: got %v", nodeText(argument), got)
		}
		if got := IsDirectIterationValue(argument, frameLoop, frameChecker, nil); got {
			t.Errorf("without a frame depth %s is not direct", nodeText(argument))
		}
	}
	tooDeep := maxStreamFrameDepth + 1
	if IsDirectIterationValue(callArguments(frames, "v")[0], frameLoop, frameChecker, &tooDeep) {
		t.Error("past the frame depth limit nothing is direct")
	}
}

func TestOutputCallClassification(t *testing.T) {
	file, typeChecker := programFile(t, `
declare const rows: { id: string }[];
declare const stream: { write(text: string): void };
for (const row of rows) {
  stream.write(JSON.stringify(row));
  console.log("row " + JSON.stringify(row));
  logger.info(JSON.stringify(row));
  report(JSON.stringify(row));
  const line = JSON.stringify(row);
  stream.write(line);
}
`)
	loop := findFirst(file, ast.IsForOfStatement)
	var serialized []*ast.Node
	tsx.ForEachDescendant(loop, func(node *ast.Node) {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && node.Expression().Name().Text() == "stringify" {
			serialized = append(serialized, node)
		}
	})
	if len(serialized) != 5 {
		t.Fatalf("got %d calls", len(serialized))
	}
	never := func() bool { return false }
	// console.log is an output call too, so the line it prints is formed once per item.
	wantOutput := []bool{true, true, false, false, true}
	for index, call := range serialized {
		if got := IsPerItemOutput(call, loop, typeChecker, never); got != wantOutput[index] {
			t.Errorf("IsPerItemOutput(%s) #%d = %v", nodeText(call), index, got)
		}
	}
	wantDiagnostic := []string{"", "console.log(\"row \" + JSON.stringify(row))", "logger.info(JSON.stringify(row))", "", ""}
	for index, call := range serialized {
		diagnostic := ConsoleDiagnosticCall(call, typeChecker)
		got := ""
		if diagnostic != nil {
			got = nodeText(diagnostic)
		}
		if got != wantDiagnostic[index] {
			t.Errorf("ConsoleDiagnosticCall #%d = %q", index, got)
		}
	}
	if got := nodeText(EnclosingText(serialized[1])); got != "\"row \" + JSON.stringify(row)" {
		t.Errorf("EnclosingText = %q", got)
	}
}

func TestIsUnboundedCollectionOfRequestInput(t *testing.T) {
	file, typeChecker := programFile(t, `
declare const req: { body: { ids: string[] } };
const ids = req.body.ids;
const fixed = [1, 2, 3];
const spreadFixed = [...fixed, 4];
const spreadIds = [...ids];
const transformed = ids.map((id) => id);
const truncated = ids.slice(0, 5);
const fromEnd = ids.slice(-5);
const tail = ids.slice(2);
check(ids); check(fixed); check(spreadFixed); check(spreadIds); check(transformed); check(truncated); check(fromEnd); check(tail);
`)
	want := []bool{true, false, false, true, true, false, false, true}
	arguments := callArguments(file, "check")
	for index, argument := range arguments {
		if got := IsUnboundedCollection(argument, typeChecker, 0, true); got != want[index] {
			t.Errorf("%s: got %v", nodeText(argument), got)
		}
	}
}
