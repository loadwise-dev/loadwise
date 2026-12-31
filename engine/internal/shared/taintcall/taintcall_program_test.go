package taintcall

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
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
func buildProgram(t *testing.T, source string) (*ast.SourceFile, *checker.Checker, *compiler.Program) {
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
	return program.GetSourceFile("/repo/a.ts"), typeChecker, program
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

// nodeWithText finds the first node of the kind whose source text is exactly text.
func nodeWithText(t *testing.T, file *ast.SourceFile, kind ast.Kind, text string) *ast.Node {
	t.Helper()
	for _, node := range descendants(file, kind) {
		if tsx.Text(file, node) == text {
			return node
		}
	}
	t.Fatalf("no %v node with text %q", kind, text)
	return nil
}

func textsOf(file *ast.SourceFile, nodes []*ast.Node) []string {
	texts := []string{}
	for _, node := range nodes {
		texts = append(texts, tsx.Text(file, node))
	}
	return texts
}

func TestAccessorReadGetterAndConstructorField(t *testing.T) {
	file, typeChecker, _ := buildProgram(t, `
class Box {
  constructor(public input: string, flag: boolean) {
    if (flag) this.later = input;
  }
  later = 'fixed';
  get value() { return this.input; }
}
const box = new Box(req, false);
box.value;
box.input;
box.later;
`)
	getterRead := AccessorRead(nodeWithText(t, file, ast.KindPropertyAccessExpression, "box.value"), typeChecker)
	if getterRead == nil || getterRead.Instance == nil || getterRead.FieldInputs != nil {
		t.Fatalf("getter read = %+v", getterRead)
	}
	if got := textsOf(file, getterRead.Returned); len(got) != 1 || got[0] != "this.input" {
		t.Errorf("getter returned %v", got)
	}
	if tsx.Text(file, getterRead.Instance.Creation) != "new Box(req, false)" {
		t.Errorf("instance creation = %q", tsx.Text(file, getterRead.Instance.Creation))
	}
	inputRead := AccessorRead(nodeWithText(t, file, ast.KindPropertyAccessExpression, "box.input"), typeChecker)
	if inputRead == nil || inputRead.Returned != nil {
		t.Fatalf("field read = %+v", inputRead)
	}
	var fieldTexts []string
	for _, input := range inputRead.FieldInputs {
		fieldTexts = append(fieldTexts, tsx.Text(file, input.Expression))
	}
	if strings.Join(fieldTexts, ",") != "req" {
		t.Errorf("parameter property inputs = %v", fieldTexts)
	}
	// `if (flag) this.later = input` is skipped for this instance because the creating call passed `false`, so only
	// the field initializer counts.
	laterRead := AccessorRead(nodeWithText(t, file, ast.KindPropertyAccessExpression, "box.later"), typeChecker)
	if laterRead == nil {
		t.Fatal("no read of box.later")
	}
	fieldTexts = nil
	for _, input := range laterRead.FieldInputs {
		fieldTexts = append(fieldTexts, tsx.Text(file, input.Expression))
	}
	if strings.Join(fieldTexts, ",") != "'fixed'" {
		t.Errorf("disabled branch inputs = %v", fieldTexts)
	}
}

func TestAccessorReadIgnoresMutatedInstance(t *testing.T) {
	file, typeChecker, _ := buildProgram(t, `
class Box { constructor(public input: string) {} }
const box = new Box(req);
box.input = 'ls';
box.input;
`)
	reads := descendants(file, ast.KindPropertyAccessExpression)
	if got := AccessorRead(reads[len(reads)-1], typeChecker); got != nil {
		t.Errorf("a written instance must not count as created in view: %+v", got)
	}
}

func TestThisFieldReadInsideConstructor(t *testing.T) {
	file, typeChecker, _ := buildProgram(t, `
class Box {
  constructor(input: string) {
    this.value = input;
    this.value = this.value.trim();
  }
  value: string;
}
const box = new Box(req);
box.value;
`)
	read := AccessorRead(nodeWithText(t, file, ast.KindPropertyAccessExpression, "box.value"), typeChecker)
	if read == nil || len(read.FieldInputs) != 1 || tsx.Text(file, read.FieldInputs[0].Expression) != "this.value.trim()" {
		t.Fatalf("last unconditional write must replace the earlier one: %+v", read)
	}
	var inner *ast.Node
	for _, access := range descendants(file, ast.KindPropertyAccessExpression) {
		if tsx.Text(file, access) == "this.value" && tsx.Text(file, tsx.Parent(access)) == "this.value.trim" {
			inner = access
		}
	}
	inputs := ThisFieldRead(inner, read.Instance, typeChecker)
	if len(inputs) != 1 || tsx.Text(file, inputs[0].Expression) != "input" {
		t.Errorf("a read inside a write's value sees only what was stored before it: %v", textsOf(file, expressionsOf(inputs)))
	}
}

func expressionsOf(inputs []FieldInput) []*ast.Node {
	nodes := []*ast.Node{}
	for _, input := range inputs {
		nodes = append(nodes, input.Expression)
	}
	return nodes
}

func TestAppendsBefore(t *testing.T) {
	file, typeChecker, _ := buildProgram(t, `
const parts = ['ls'];
parts.push(first);
parts.push(second);
parts.splice(0);
parts.push(third);
parts.join(' ');
const items = ['x'];
items.push(late);
items[0];
`)
	declaration := nodeWithText(t, file, ast.KindVariableDeclaration, "parts = ['ls']")
	var use *ast.Node
	for _, identifier := range descendants(file, ast.KindIdentifier) {
		if identifier.Text() == "parts" && tsx.Parent(identifier).Kind == ast.KindPropertyAccessExpression && tsx.Text(file, tsx.Parent(identifier)) == "parts.join" {
			use = identifier
		}
	}
	if use == nil {
		t.Fatal("no use")
	}
	appends := AppendsBefore(declaration, use, typeChecker, declaration.Initializer())
	if got := textsOf(file, appends); len(got) != 1 || got[0] != "parts.push(third)" {
		t.Errorf("only the append after the last reset reaches the read, got %v", got)
	}
	itemsDeclaration := nodeWithText(t, file, ast.KindVariableDeclaration, "items = ['x']")
	var itemsUse *ast.Node
	for _, identifier := range descendants(file, ast.KindIdentifier) {
		if identifier.Text() == "items" && tsx.Parent(identifier).Kind == ast.KindElementAccessExpression {
			itemsUse = identifier
		}
	}
	if got := AppendsBefore(itemsDeclaration, itemsUse, typeChecker, itemsDeclaration.Initializer()); len(got) != 0 {
		t.Errorf("a push cannot reach a read of a literal element, got %v", textsOf(file, got))
	}
}

func TestLiteralIndex(t *testing.T) {
	file, _, _ := buildProgram(t, `x = [0, '1', '01', 1.5, '-1', 0x10, ''];`)
	want := []struct {
		value float64
		ok    bool
	}{{0, true}, {1, true}, {0, false}, {0, false}, {0, false}, {16, true}, {0, false}}
	literals := descendants(file, ast.KindArrayLiteralExpression)[0].Elements()
	for index, literal := range literals {
		value, ok := literalIndex(literal)
		if ok != want[index].ok || (ok && value != want[index].value) {
			t.Errorf("literalIndex(%s) = %v, %v", tsx.Text(file, literal), value, ok)
		}
	}
}

func TestEscapesWithWrappedLiterals(t *testing.T) {
	file, typeChecker, _ := buildProgram(t, `
declare const value: string;
value.replace((/[.*+?^${}()|[\]\\]/g), "\\$&" as const);
value.replace((/[\\*()\0]/g), "\\2a" as const);
`)
	calls := descendants(file, ast.KindCallExpression)
	if len(calls) != 2 || !taintpath.IsRegexEscape(calls[0], typeChecker) || !taintpath.IsLdapFilterEscape(calls[1], typeChecker) {
		t.Fatal("wrapped escape literals should behave like unwrapped literals")
	}
}

func TestQuotedDtoProperty(t *testing.T) {
	file, typeChecker, _ := buildProgram(t, `
class Base { 'userId': string; }
class Derived extends Base {}
`)
	derived := nodeWithText(t, file, ast.KindClassDeclaration, "class Derived extends Base {}")
	member := findProperty(derived, "userId", typeChecker, 0)
	if member == nil || tsx.Text(file, member.Name()) != "'userId'" {
		t.Fatal("expected inherited quoted property")
	}
}

func TestSchemaShapeAndCall(t *testing.T) {
	file, typeChecker, _ := buildProgram(t, `
import { z } from 'zod';
import Joi from 'joi';
const id = z.string().uuid();
const name = z.string().min(2);
const body = z.object({ id, name }).strict();
const age = Joi.number().integer();
const choice = z.union([z.number(), z.boolean()] as const);
const negative = z.literal(-1 as const);
const listed = z.literal([(-1), 'one' as const] as const);
const mixed = z.union([z.number(), z.string()] as const);
id.parse(req.params.id);
body.safeParse(req.body);
Joi.attempt(req.query.q, age);
`)
	shapeOf := func(name string) *model.SchemaShape {
		for _, declaration := range descendants(file, ast.KindVariableDeclaration) {
			if declaration.Name().Text() == name {
				return SchemaShape(declaration.Name(), typeChecker, 0, nil)
			}
		}
		t.Fatalf("no declaration %s", name)
		return nil
	}
	if shape := shapeOf("id"); shape == nil || shape.Kind != "closed" {
		t.Errorf("z.string().uuid() = %+v", shape)
	}
	if shape := shapeOf("name"); shape == nil || shape.Kind != "open" {
		t.Errorf("z.string().min(2) = %+v", shape)
	}
	shape := shapeOf("body")
	if shape == nil || shape.Kind != "object" || shape.KeepsUnknownFields || shape.Fields == nil || shape.Fields.Len() != 2 {
		t.Errorf("z.object({...}).strict() = %+v", shape)
	}
	if shape := shapeOf("age"); shape == nil || shape.Kind != "closed" {
		t.Errorf("Joi.number().integer() = %+v", shape)
	}
	for _, name := range []string{"choice", "negative", "listed"} {
		if shape := shapeOf(name); shape == nil || shape.Kind != "closed" {
			t.Errorf("%s should be closed, got %+v", name, shape)
		}
	}
	if shape := shapeOf("mixed"); shape == nil || shape.Kind != "open" {
		t.Errorf("mixed union should remain open, got %+v", shape)
	}
	parse := SchemaCall(nodeWithText(t, file, ast.KindCallExpression, "id.parse(req.params.id)"), typeChecker)
	if parse == nil || parse.Wrapper != "" || tsx.Text(file, parse.Input) != "req.params.id" || tsx.Text(file, parse.Schema) != "id" {
		t.Errorf("parse = %+v", parse)
	}
	safeParse := SchemaCall(nodeWithText(t, file, ast.KindCallExpression, "body.safeParse(req.body)"), typeChecker)
	if safeParse == nil || safeParse.Wrapper != "data" {
		t.Errorf("safeParse = %+v", safeParse)
	}
	attempt := SchemaCall(nodeWithText(t, file, ast.KindCallExpression, "Joi.attempt(req.query.q, age)"), typeChecker)
	if attempt == nil || tsx.Text(file, attempt.Input) != "req.query.q" || tsx.Text(file, attempt.Schema) != "age" {
		t.Errorf("attempt = %+v", attempt)
	}
}

func TestPropagation(t *testing.T) {
	file, typeChecker, _ := buildProgram(t, `
declare const value: string;
JSON.parse(value);
Object.assign({}, value);
value.trim();
value.concat(value);
String(value);
ids.map(() => '?');
ids.map(Number);
ids.filter((id) => typeof id === 'number');
unknown(value);
`)
	cases := []struct {
		call       string
		from       model.PropagationSource
		name       string
		none       bool
		stringBool *bool
	}{
		{call: "JSON.parse(value)", from: model.PropagationSourceKeep, name: "parse"},
		{call: "Object.assign({}, value)", from: model.PropagationSourceKeepAny, name: "assign"},
		{call: "String(value)", from: model.PropagationSourceFirst, name: "String"},
		{call: "value.trim()", from: model.PropagationSourceReceiver, name: "trim"},
		{call: "ids.map(() => '?')", none: true},
		{call: "ids.map(Number)", none: true},
		{call: "ids.filter((id) => typeof id === 'number')", none: true},
		{call: "unknown(value)", none: true},
	}
	for _, test := range cases {
		got := Propagation(nodeWithText(t, file, ast.KindCallExpression, test.call), typeChecker)
		if test.none {
			if got != nil {
				t.Errorf("Propagation(%s) = %+v, want none", test.call, got)
			}
			continue
		}
		if got == nil || got.From != test.from || got.Name == nil || *got.Name != test.name {
			t.Errorf("Propagation(%s) = %+v", test.call, got)
		}
	}
}

func TestUpdateFieldAndObjectField(t *testing.T) {
	name, other := "name", "other"
	label := "req.body"
	tainted := &model.TaintResult{Taint: model.TaintKindScalar, Label: &label, Steps: []model.TraceStep{{}}}
	record := UpdateField(nil, []*string{&name}, tainted, true)
	if record == nil || record.ObjectFields == nil || !record.ObjectFields.Has("name") || record.ObjectSteps == nil || *record.ObjectSteps != 1 {
		t.Fatalf("UpdateField on nothing = %+v", record)
	}
	cleared := UpdateField(record, []*string{&name}, nil, true)
	if cleared.ObjectFields.Has("name") || !cleared.CleanObjectFields.Has("name") {
		t.Errorf("a clean replacing write must mark the field clean: %+v", cleared)
	}
	if got := ObjectField(cleared, &name); got != nil {
		t.Errorf("ObjectField of a clean field = %+v", got)
	}
	if got := ObjectField(record, &name); got == nil || got.Steps == nil {
		t.Errorf("ObjectField of a tainted field = %+v", got)
	}
	if got := ObjectField(record, &other); got != nil {
		t.Errorf("an unknown field of a literal result is clean: %+v", got)
	}
	if got := UpdateField(nil, []*string{nil}, nil, true); got != nil {
		t.Errorf("an unnamed write of nothing stays nothing: %+v", got)
	}
}

func TestResolutionCacheReusesSettledAndBreaksCycles(t *testing.T) {
	file, _, _ := buildProgram(t, `a; b;`)
	identifiers := descendants(file, ast.KindIdentifier)
	first, second := identifiers[0], identifiers[1]
	label := "x"
	evaluations := map[*ast.Node]int{}
	var resolve ResolveExpression
	resolve = CreateResolutionCache(func(expression *ast.Node, state model.TaintState) *model.TaintResult {
		evaluations[expression]++
		if expression == first {
			// `a` depends on itself through `b`: the inner re-entry is a cycle and answers nothing.
			if resolve(second, state) != nil {
				return &model.TaintResult{Taint: model.TaintKindScalar, Label: &label}
			}
			return nil
		}
		resolve(first, state)
		return &model.TaintResult{Taint: model.TaintKindScalar, Label: &label}
	}, nil)
	state := model.TaintState{SinkKind: model.SinkKindSQL}
	if resolve(first, state) == nil {
		t.Fatal("expected a result")
	}
	before := evaluations[first]
	if resolve(first, state) == nil || evaluations[first] != before {
		t.Error("a settled value must answer from the cache")
	}
	if evaluations[first] > 2 {
		t.Errorf("cycle was evaluated %d times", evaluations[first])
	}
	if resolve(first, model.TaintState{SinkKind: model.SinkKindSQL, Hops: 1}); evaluations[first] == before {
		t.Error("another hop count is another cache key")
	}
}

func TestValidatesOriginalString(t *testing.T) {
	file, typeChecker, program := buildProgram(t, `
import Joi from 'joi';
import { z } from 'zod';
const joiSchema = Joi.object({ name: Joi.string().required() });
const zodSchema = z.object({ name: z.string().min(2) });
async function checked(req) {
  const { name } = req.body;
  await joiSchema.validateAsync({ name });
  find(name);
}
async function unchecked(req) {
  const { name } = req.body;
  await joiSchema.validate({ name });
  find(name);
}
function zodChecked(req) {
  const { name } = req.body;
  zodSchema.parse({ name });
  find(name);
}
function zodSafe(req) {
  const { name } = req.body;
  zodSchema.safeParse({ name });
  find(name);
}
`)
	findCalls := descendants(file, ast.KindCallExpression)
	var arguments []*ast.Node
	for _, call := range findCalls {
		if tsx.Text(file, call.Expression()) == "find" {
			arguments = append(arguments, call.Arguments()[0])
		}
	}
	want := []bool{true, false, true, false}
	if len(arguments) != len(want) {
		t.Fatalf("found %d find calls", len(arguments))
	}
	for index, argument := range arguments {
		if got := ValidatesOriginalString(argument, typeChecker, program); got != want[index] {
			t.Errorf("ValidatesOriginalString(call %d) = %v, want %v", index, got, want[index])
		}
	}
}

func TestHasFixedH3Url(t *testing.T) {
	file, typeChecker, _ := buildProgram(t, `
function fixed(event) {
  const url = getRequestURL(event);
  url.href = 'https://example.com/fixed';
  go(url);
}
function partial(event) {
  const url = getRequestURL(event);
  url.host = 'example.com';
  go(url);
}
`)
	var uses []*ast.Node
	for _, call := range descendants(file, ast.KindCallExpression) {
		if tsx.Text(file, call.Expression()) == "go" {
			uses = append(uses, call.Arguments()[0])
		}
	}
	var sources []*ast.Node
	for _, declaration := range descendants(file, ast.KindVariableDeclaration) {
		sources = append(sources, declaration.Initializer())
	}
	if len(uses) != 2 || len(sources) != 2 {
		t.Fatalf("setup: %d uses, %d sources", len(uses), len(sources))
	}
	if !HasFixedH3Url(uses[0], sources[0], typeChecker) {
		t.Error("a fully replaced href fixes the destination")
	}
	if HasFixedH3Url(uses[1], sources[1], typeChecker) {
		t.Error("a host setter alone does not fix the destination")
	}
	if HasFixedH3Url(uses[0], nil, typeChecker) {
		t.Error("without a source node nothing is proven")
	}
}
